package web

import (
	"net/http"
	"net/url"
	"strings"

	"koballwiki/internal/markup"
	"koballwiki/internal/store"
)

func (a *app) redirectDocument(w http.ResponseWriter, r *http.Request, doc store.Revision, data map[string]any) bool {
	q := r.URL.Query()
	if q.Has("noredirect") || q.Get("redirect") == "no" {
		return false
	}
	if q.Has("from") || q.Has("redirectfrom") {
		// A bookmarked source is only meaningful while its readable chain still leads here.
		sources := append(q["from"], q["redirectfrom"]...)
		if len(sources) != 1 || !validTitle(sources[0]) || sources[0] == doc.Title || !a.auth.Allowed(r, sources[0], "read") {
			return false
		}
		source, err := a.db.Get(r.Context(), sources[0], 0)
		if err == nil && !source.Deleted {
			if target, _ := a.redirectTarget(r, source, doc.Title); target == doc.Title {
				data["RedirectFrom"] = source.Title
			}
		}
		return false
	}
	target, fragment := a.redirectTarget(r, doc, "")
	if target == "" {
		return false
	}
	dest := "/w/" + url.PathEscape(target) + "?from=" + url.QueryEscape(doc.Title)
	if fragment != "" {
		if !strings.HasPrefix(fragment, "s-") && !strings.HasPrefix(fragment, "fn-") {
			fragment = "wiki-" + fragment
		}
		dest += "#" + url.PathEscape(fragment)
	}
	http.Redirect(w, r, dest, http.StatusFound)
	return true
}

// Stop at the last readable title, even if the page is missing or the next hop loops.
func (a *app) redirectTarget(r *http.Request, doc store.Revision, stop string) (target, fragment string) {
	seen := map[string]bool{doc.Title: true}
	for range 8 {
		next, anchor := markup.LinkTarget(markup.Redirect(doc.Text), doc.Title)
		if !validTitle(next) || seen[next] || !a.auth.Allowed(r, next, "read") {
			break
		}
		target = next
		if anchor != "" {
			fragment = anchor
		}
		if target == stop {
			break
		}
		seen[target] = true
		d, err := a.db.Get(r.Context(), target, 0)
		if err != nil || d.Deleted {
			break
		}
		doc = d
	}
	return target, fragment
}
