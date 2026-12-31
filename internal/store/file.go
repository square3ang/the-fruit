package store

import (
	"context"
	"net/url"
	"regexp"
	"strings"
)

var imageKey = regexp.MustCompile(`^i/[0-9a-fA-F]{64}\.(jpg|png|svg|webp)$`)

func (s *Store) FileURL(ctx context.Context, title, base string) (string, error) {
	if !strings.HasPrefix(title, "파일:") || base == "" {
		return "", ErrNotFound
	}
	r, err := s.Get(ctx, title, 0)
	if err != nil {
		return "", err
	}
	if r.Deleted || r.FileKey == "" {
		return "", ErrNotFound
	}
	return objectURL(base, r.FileKey)
}

func objectURL(base, key string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(base, `\%?#`) {
		return "", ErrForbidden
	}
	if u.IsAbs() {
		if u.Scheme != "https" || u.Hostname() == "" {
			return "", ErrForbidden
		}
	} else if !strings.HasPrefix(base, "/") || strings.HasPrefix(base, "//") || u.Host != "" {
		return "", ErrForbidden
	}
	if !imageKey.MatchString(key) {
		return "", ErrForbidden
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + key
	u.RawPath = ""
	return u.String(), nil
}
