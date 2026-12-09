package site

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"net/url"
	"time"

	"mdpub/internal/db"
)

type atomFeed struct {
	XMLName xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	Title   string      `xml:"title"`
	ID      string      `xml:"id"`
	Updated string      `xml:"updated"`
	Links   []atomLink  `xml:"link"`
	Author  atomPerson  `xml:"author"`
	Gen     string      `xml:"generator"`
	Entries []atomEntry `xml:"entry"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr,omitempty"`
	Type string `xml:"type,attr,omitempty"`
	Href string `xml:"href,attr"`
}

type atomPerson struct {
	Name string `xml:"name"`
}

type atomText struct {
	Type string `xml:"type,attr,omitempty"`
	Body string `xml:",chardata"`
}

type atomEntry struct {
	Title     string    `xml:"title"`
	ID        string    `xml:"id"`
	Link      atomLink  `xml:"link"`
	Published string    `xml:"published"`
	Updated   string    `xml:"updated"`
	Summary   *atomText `xml:"summary,omitempty"`
	Content   atomText  `xml:"content"`
}

func atomTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// entryID is a tag: URI that stays stable when the slug changes.
func (s *Site) entryID(a *db.Article) string {
	host := s.cfg.BaseURL
	if u, err := url.Parse(s.cfg.BaseURL); err == nil {
		host = u.Hostname()
	}
	return fmt.Sprintf("tag:%s,%s:article-%d", host, a.CreatedAt.UTC().Format("2006-01-02"), a.ID)
}

func (s *Site) buildFeed(articles []*db.Article) ([]byte, error) {
	f := atomFeed{
		Title: s.cfg.SiteTitle,
		ID:    s.cfg.BaseURL + "/",
		Links: []atomLink{
			{Rel: "self", Type: "application/atom+xml", Href: s.cfg.BaseURL + "/feed.xml"},
			{Rel: "alternate", Type: "text/html", Href: s.cfg.BaseURL + "/"},
		},
		Author: atomPerson{Name: s.cfg.SiteTitle},
		Gen:    "mdpub",
	}
	var updated time.Time
	for _, a := range articles {
		res, err := s.md.Render(a.Body)
		if err != nil {
			return nil, err
		}
		e := atomEntry{
			Title:     a.Title,
			ID:        s.entryID(a),
			Link:      atomLink{Rel: "alternate", Type: "text/html", Href: s.ArticleURL(a.Slug)},
			Published: atomTime(a.PublishedAt),
			Updated:   atomTime(a.UpdatedAt),
			Content:   atomText{Type: "html", Body: s.absolutize(res.HTML)},
		}
		if a.Description != "" {
			e.Summary = &atomText{Type: "text", Body: a.Description}
		}
		f.Entries = append(f.Entries, e)
		if a.UpdatedAt.After(updated) {
			updated = a.UpdatedAt
		}
	}
	if updated.IsZero() {
		updated = time.Unix(0, 0)
	}
	f.Updated = atomTime(updated)
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}
