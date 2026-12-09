package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"mdpub/internal/db"
	"mdpub/internal/imageproc"
	"mdpub/internal/site"
)

var mediaRef = regexp.MustCompile(`/_media/([0-9a-f]{64})\.`)
var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (s *Server) mediaPath(img *db.Image) string {
	return filepath.Join(s.cfg.PublicDir(), site.MediaDir, img.FileName())
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	// Allow some room for the multipart envelope.
	r.Body = http.MaxBytesReader(w, r.Body, s.cfg.MaxUploadBytes+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		s.adminError(w, r, http.StatusBadRequest, "multipart/form-data で送信してください")
		return
	}
	var data []byte
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			s.uploadReadError(w, r, err)
			return
		}
		if part.FormName() != "file" {
			part.Close()
			continue
		}
		data, err = io.ReadAll(io.LimitReader(part, s.cfg.MaxUploadBytes+1))
		part.Close()
		if err != nil {
			s.uploadReadError(w, r, err)
			return
		}
		break
	}
	if data == nil {
		s.adminError(w, r, http.StatusBadRequest, "ファイルがありません")
		return
	}
	if int64(len(data)) > s.cfg.MaxUploadBytes {
		s.adminError(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("ファイルが大きすぎます（上限 %d MB）", s.cfg.MaxUploadBytes>>20))
		return
	}

	res, err := imageproc.Process(data, s.cfg.ImageMaxEdge)
	if err != nil {
		status := http.StatusUnprocessableEntity
		if errors.Is(err, imageproc.ErrUnsupported) {
			status = http.StatusUnsupportedMediaType
		}
		s.adminError(w, r, status, "画像を処理できません: "+err.Error())
		return
	}
	img, err := s.storeImage(r.Context(), res)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.log.Info("image uploaded", "file", img.FileName(), "bytes", img.Size, "width", img.Width, "height", img.Height)
	writeJSON(w, http.StatusOK, map[string]any{
		"url":    "/_media/" + img.FileName(),
		"width":  img.Width,
		"height": img.Height,
		"size":   img.Size,
	})
}

func (s *Server) uploadReadError(w http.ResponseWriter, r *http.Request, err error) {
	var mbe *http.MaxBytesError
	if errors.As(err, &mbe) {
		s.adminError(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("ファイルが大きすぎます（上限 %d MB）", s.cfg.MaxUploadBytes>>20))
		return
	}
	s.adminError(w, r, http.StatusBadRequest, "アップロードを読み取れません: "+err.Error())
}

// storeImage writes the processed image (deduplicated by hash) and records it.
func (s *Server) storeImage(ctx context.Context, res *imageproc.Result) (*db.Image, error) {
	img := &db.Image{Hash: res.Hash, Ext: res.Ext(), Size: int64(len(res.Data)), Width: res.Width, Height: res.Height}
	path := s.mediaPath(img)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := site.WriteFileAtomic(path, res.Data); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	if err := s.db.InsertImage(ctx, img); err != nil {
		return nil, err
	}
	return img, nil
}

// unreferencedImages returns images not referenced by any article body
// (drafts included), plus the total number of images.
func (s *Server) unreferencedImages(ctx context.Context) ([]*db.Image, int, error) {
	images, err := s.db.ListImages(ctx)
	if err != nil {
		return nil, 0, err
	}
	bodies, err := s.db.AllBodies(ctx)
	if err != nil {
		return nil, 0, err
	}
	used := map[string]bool{}
	for _, b := range bodies {
		for _, m := range mediaRef.FindAllStringSubmatch(b, -1) {
			used[m[1]] = true
		}
	}
	var out []*db.Image
	for _, img := range images {
		if !used[img.Hash] {
			out = append(out, img)
		}
	}
	return out, len(images), nil
}

func (s *Server) handleImages(w http.ResponseWriter, r *http.Request) {
	imgs, total, err := s.unreferencedImages(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	d := s.pageData(r, "未参照の画像")
	d.Images, d.ImageTotal = imgs, total
	s.render(w, http.StatusOK, "images", d)
}

func (s *Server) deleteImage(ctx context.Context, img *db.Image) error {
	if err := os.Remove(s.mediaPath(img)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return s.db.DeleteImage(ctx, img.Hash)
}

func (s *Server) handleImageDelete(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !hashRe.MatchString(hash) {
		http.NotFound(w, r)
		return
	}
	// Re-check under the current state: never delete a referenced image.
	imgs, _, err := s.unreferencedImages(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, img := range imgs {
		if img.Hash == hash {
			if err := s.deleteImage(r.Context(), img); err != nil {
				s.serverError(w, r, err)
				return
			}
			s.log.Info("image deleted", "file", img.FileName())
			http.Redirect(w, r, "/_admin/images?msg=image-deleted", http.StatusSeeOther)
			return
		}
	}
	s.adminError(w, r, http.StatusConflict, "この画像は存在しないか、記事から参照されています")
}

func (s *Server) handleImagesDeleteUnreferenced(w http.ResponseWriter, r *http.Request) {
	imgs, _, err := s.unreferencedImages(r.Context())
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, img := range imgs {
		if err := s.deleteImage(r.Context(), img); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	s.log.Info("unreferenced images deleted", "count", len(imgs))
	http.Redirect(w, r, "/_admin/images?msg=images-deleted", http.StatusSeeOther)
}
