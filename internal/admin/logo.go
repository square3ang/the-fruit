package admin

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type Logo struct {
	Light, Dark string
}

func (l Logo) Validate() error {
	if l.Light == "" && l.Dark != "" {
		return errors.New("기본 로고 주소도 입력해 주세요.")
	}
	for _, raw := range []string{l.Light, l.Dark} {
		if raw == "" {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || !field(raw, 2048) || strings.IndexFunc(raw, unicode.IsSpace) >= 0 ||
			strings.ContainsAny(raw, `\,"'<>`) || u.User != nil ||
			!(u.Scheme == "https" && u.Hostname() != "" ||
				strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")) {
			return errors.New("로고 주소는 https:// 또는 /로 시작하는 2048바이트 이내의 이미지 주소를 입력해 주세요.")
		}
	}
	return nil
}

func logoEvent(actor string, fields url.Values) (Event, error) {
	if len(fields["logo"]) != 1 || len(fields["logo_dark"]) != 1 {
		return Event{}, errors.New("로고 설정 양식을 확인해 주세요.")
	}
	l := Logo{strings.TrimSpace(fields.Get("logo")), strings.TrimSpace(fields.Get("logo_dark"))}
	if err := l.Validate(); err != nil {
		return Event{}, err
	}
	reason := "로고 변경"
	if l.Light == "" {
		reason = "사이트 이름으로 표시"
	}
	return Event{Kind: "logo", Action: "logo", Target: "사이트 로고", Actor: actor, Reason: reason, Time: time.Now().UTC(), Logo: &l}, nil
}

// The audit entry and the setting are one write. An empty pair overrides deployment defaults.
func (s *Service) SiteLogo(ctx context.Context, fallback Logo) (Logo, error) {
	s.dataMu.RLock()
	defer s.dataMu.RUnlock()
	e, err := s.latest(ctx, "logo", "사이트 로고")
	if err != nil || e.Logo == nil {
		return fallback, err
	}
	if err := e.Logo.Validate(); err != nil {
		return fallback, err
	}
	return *e.Logo, nil
}
