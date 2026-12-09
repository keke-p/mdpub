package server

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"mdpub/internal/auth"
	"mdpub/internal/db"
	"mdpub/internal/slug"
)

// maxFormBytes limits article form submissions.
const maxFormBytes = 8 << 20

// adminData is the data passed to every admin template.
type adminData struct {
	Title        string
	CSRF         string
	LoginCSRF    string
	LoggedIn     bool
	Flash        string
	Error        string
	AssetVersion string
	BaseURL      string

	Articles   []*db.Article
	Article    *db.Article
	IsNew      bool
	Images     []*db.Image
	ImageTotal int
}

var flashMessages = map[string]string{
	"created":        "記事を作成しました",
	"saved":          "保存しました",
	"deleted":        "記事を削除しました",
	"rebuilt":        "すべてのページを再生成しました",
	"image-deleted":  "画像を削除しました",
	"images-deleted": "未参照の画像を削除しました",
}

func (s *Server) pageData(r *http.Request, title string) *adminData {
	d := &adminData{
		Title:        title,
		AssetVersion: s.site.AssetVersion(),
		BaseURL:      s.cfg.BaseURL,
		Flash:        flashMessages[r.URL.Query().Get("msg")],
	}
	if sess := sessionFrom(r.Context()); sess != nil {
		d.LoggedIn = true
		d.CSRF = sess.CSRFToken
	}
	return d
}

func (s *Server) render(w http.ResponseWriter, status int, page string, d *adminData) {
	var buf bytes.Buffer
	if err := s.admin[page].Execute(&buf, d); err != nil {
		s.log.Error("render admin template", "page", page, "err", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

// adminError reports an error as JSON (fetch requests) or plain text.
func (s *Server) adminError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(msg + "\n"))
}

func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	s.adminError(w, r, http.StatusInternalServerError, "サーバーエラーが発生しました: "+err.Error())
}

func parseForm(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		return r.ParseMultipartForm(maxFormBytes)
	}
	return r.ParseForm()
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	articles, err := s.db.ListArticles(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := s.pageData(r, "記事")
	d.Articles = articles
	s.render(w, http.StatusOK, "list", d)
}

func (s *Server) handleNew(w http.ResponseWriter, r *http.Request) {
	d := s.pageData(r, "新規作成")
	d.IsNew = true
	d.Article = &db.Article{Status: db.StatusDraft}
	s.render(w, http.StatusOK, "edit", d)
}

func (s *Server) articleFromPath(w http.ResponseWriter, r *http.Request) (*db.Article, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return nil, false
	}
	a, err := s.db.GetArticle(r.Context(), id)
	if errors.Is(err, db.ErrNotFound) {
		http.NotFound(w, r)
		return nil, false
	}
	if err != nil {
		s.serverError(w, r, err)
		return nil, false
	}
	return a, true
}

func (s *Server) handleEdit(w http.ResponseWriter, r *http.Request) {
	a, ok := s.articleFromPath(w, r)
	if !ok {
		return
	}
	d := s.pageData(r, a.Title)
	d.Article = a
	s.render(w, http.StatusOK, "edit", d)
}

// Limits for an article's reader password.
const (
	minPagePassword = 4
	maxPagePassword = 200
)

// articleFromForm reads and validates the edit form. existing is the
// stored article (nil when creating); its password is kept unless the form
// sets a new one or clears it.
func articleFromForm(r *http.Request, existing *db.Article) (*db.Article, error) {
	a := &db.Article{
		Title:       strings.TrimSpace(r.PostFormValue("title")),
		Slug:        strings.TrimSpace(r.PostFormValue("slug")),
		Description: strings.TrimSpace(r.PostFormValue("description")),
		Body:        strings.ReplaceAll(r.PostFormValue("body"), "\r\n", "\n"),
	}
	if existing != nil {
		a.ID = existing.ID
		a.PasswordHash = existing.PasswordHash
	}
	switch r.PostFormValue("status") {
	case db.StatusDraft:
		a.Status = db.StatusDraft
	case db.StatusPublished:
		a.Status = db.StatusPublished
	case db.VisibilityUnlisted:
		a.Status, a.Unlisted = db.StatusPublished, true
	}
	if r.PostFormValue("page_password_clear") != "" {
		a.PasswordHash = ""
	}
	if pw := r.PostFormValue("page_password"); pw != "" {
		if n := utf8.RuneCountInString(pw); n < minPagePassword || n > maxPagePassword {
			return a, fmt.Errorf("閲覧パスワードは%d〜%d文字にしてください", minPagePassword, maxPagePassword)
		}
		h, err := auth.HashPassword(pw)
		if err != nil {
			return a, err
		}
		a.PasswordHash = h
	}
	switch {
	case a.Title == "":
		return a, errors.New("タイトルを入力してください")
	case utf8.RuneCountInString(a.Title) > 300:
		return a, errors.New("タイトルが長すぎます（300文字まで）")
	case utf8.RuneCountInString(a.Description) > 500:
		return a, errors.New("descriptionが長すぎます（500文字まで）")
	case a.Status == "":
		return a, errors.New("状態が不正です")
	}
	if err := slug.Validate(a.Slug); err != nil {
		return a, errors.New("slugが不正です: " + err.Error())
	}
	return a, nil
}

type saveResponse struct {
	OK        bool   `json:"ok"`
	ID        int64  `json:"id"`
	Created   bool   `json:"created,omitempty"`
	EditURL   string `json:"editURL"`
	PublicURL string `json:"publicURL,omitempty"`
	Message   string `json:"message"`
	// HasPassword reports whether a reader password is stored.
	HasPassword bool `json:"hasPassword"`
}

func (s *Server) saveFailed(w http.ResponseWriter, r *http.Request, a *db.Article, isNew bool, status int, msg string) {
	if wantsJSON(r) {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	d := s.pageData(r, "編集")
	d.Article, d.IsNew, d.Error = a, isNew, msg
	s.render(w, status, "edit", d)
}

func (s *Server) saveSucceeded(w http.ResponseWriter, r *http.Request, a *db.Article, created bool, msg string) {
	editURL := "/_admin/articles/" + strconv.FormatInt(a.ID, 10)
	if wantsJSON(r) {
		resp := saveResponse{OK: true, ID: a.ID, Created: created, EditURL: editURL, Message: msg, HasPassword: a.HasPassword()}
		if a.IsPublished() {
			resp.PublicURL = "/" + a.Slug + "/"
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}
	key := "saved"
	if created {
		key = "created"
	}
	http.Redirect(w, r, editURL+"?msg="+key, http.StatusSeeOther)
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.adminError(w, r, http.StatusBadRequest, "フォームを読み取れません: "+err.Error())
		return
	}
	a, err := articleFromForm(r, nil)
	if err != nil {
		s.saveFailed(w, r, a, true, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if err := s.db.CreateArticle(r.Context(), a); err != nil {
		if errors.Is(err, db.ErrSlugTaken) {
			s.saveFailed(w, r, a, true, http.StatusConflict, "このslugは既に使われています")
			return
		}
		s.serverError(w, r, err)
		return
	}
	if err := s.site.ArticleSaved(r.Context(), nil, a); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("article created", "id", a.ID, "slug", a.Slug, "status", a.Status)
	s.saveSucceeded(w, r, a, true, "作成しました")
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	existing, ok := s.articleFromPath(w, r)
	if !ok {
		return
	}
	if err := parseForm(w, r); err != nil {
		s.adminError(w, r, http.StatusBadRequest, "フォームを読み取れません: "+err.Error())
		return
	}
	a, err := articleFromForm(r, existing)
	if err != nil {
		s.saveFailed(w, r, a, false, http.StatusUnprocessableEntity, err.Error())
		return
	}
	prev, err := s.db.UpdateArticle(r.Context(), a)
	if err != nil {
		if errors.Is(err, db.ErrSlugTaken) {
			s.saveFailed(w, r, a, false, http.StatusConflict, "このslugは既に使われています")
			return
		}
		s.serverError(w, r, err)
		return
	}
	if err := s.site.ArticleSaved(r.Context(), prev, a); err != nil {
		s.serverError(w, r, err)
		return
	}
	msg := saveMessage(prev, a)
	s.log.Info("article updated", "id", a.ID, "slug", a.Slug, "status", a.Status)
	s.saveSucceeded(w, r, a, false, msg)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	a, ok := s.articleFromPath(w, r)
	if !ok {
		return
	}
	prev, err := s.db.DeleteArticle(r.Context(), a.ID)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if err := s.site.ArticleDeleted(r.Context(), prev); err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("article deleted", "id", a.ID, "slug", a.Slug)
	http.Redirect(w, r, "/_admin/?msg=deleted", http.StatusSeeOther)
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if err := parseForm(w, r); err != nil {
		s.adminError(w, r, http.StatusBadRequest, "本文を読み取れません: "+err.Error())
		return
	}
	res, err := s.site.Render(strings.ReplaceAll(r.PostFormValue("body"), "\r\n", "\n"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"html":       res.HTML,
		"hasMermaid": res.HasMermaid,
		"hasMath":    res.HasMath,
	})
}

func (s *Server) handleRebuild(w http.ResponseWriter, r *http.Request) {
	if err := s.site.RebuildAll(r.Context()); err != nil {
		s.serverError(w, r, err)
		return
	}
	http.Redirect(w, r, "/_admin/?msg=rebuilt", http.StatusSeeOther)
}

// saveMessage describes what an update did to the public site.
func saveMessage(prev, a *db.Article) string {
	msg := "保存しました"
	switch {
	case a.IsListed() && !prev.IsPublished():
		msg = "公開しました"
	case a.IsUnlisted() && !prev.IsPublished():
		msg = "非公開ページとして公開しました（一覧・フィードには表示されません）"
	case !a.IsPublished() && prev.IsPublished():
		msg = "下書きに戻し、公開ページを削除しました"
	case a.IsUnlisted() && prev.IsListed():
		msg = "非公開にしました（一覧・フィードから外しました）"
	case a.IsListed() && prev.IsUnlisted():
		msg = "公開して一覧・フィードに表示しました"
	case a.IsPublished():
		msg = "保存して公開ページを更新しました"
	}
	switch {
	case a.IsProtected() && !prev.IsProtected():
		msg += "。閲覧にはパスワードが必要です"
	case a.IsProtected() && a.PasswordHash != prev.PasswordHash:
		msg += "。閲覧パスワードを変更しました"
	case a.IsUnlisted() && prev.IsProtected():
		msg += "。パスワードなしで閲覧できます"
	}
	return msg
}
