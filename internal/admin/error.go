package admin

import (
	"mime"
	"net/http"
	"strconv"
	"strings"
)

// Only admin page navigations opt into HTML. Preserve plain errors for form posts and non-browser clients.
func (s *Service) navigationError(w http.ResponseWriter, r *http.Request, status int, message string) {
	if s.RenderError != nil && r.Method == http.MethodGet {
		for part := range strings.SplitSeq(r.Header.Get("Accept"), ",") {
			media, params, err := mime.ParseMediaType(part)
			if err != nil || media != "text/html" {
				continue
			}
			quality, _ := strconv.ParseFloat(params["q"], 64)
			if params["q"] == "" || quality > 0 && quality <= 1 {
				s.RenderError(w, r, status, message)
				return
			}
		}
	}
	if status == http.StatusNotFound {
		http.NotFound(w, r)
		return
	}
	http.Error(w, message, status)
}
