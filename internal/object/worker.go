package object

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"
)

type uploadWorker struct {
	origin, token string
	client        *http.Client
}

func workerFromEnv() (*Bucket, error) {
	origin, token := os.Getenv("R2_UPLOAD_URL"), os.Getenv("R2_UPLOAD_TOKEN")
	if origin == "" && token == "" {
		return nil, nil
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || origin != "https://"+u.Host ||
		!regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(token) {
		return nil, errors.New("invalid R2 upload worker configuration")
	}
	return &Bucket{worker: &uploadWorker{origin, token, &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}}, nil
}

var workerKey = regexp.MustCompile(`^i/[0-9a-f]{64}\.(png|jpg|webp)$`)

func (w *uploadWorker) put(ctx context.Context, key, mime string, data []byte) error {
	if !workerKey.MatchString(key) || len(data) == 0 || len(data) > 10<<20 {
		return os.ErrInvalid
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, w.origin+"/"+key, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+w.token)
	req.Header.Set("Content-Type", mime)
	req.Header.Set("If-None-Match", "*")
	res, err := w.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return errors.New("R2 upload failed")
	}
	return nil
}
