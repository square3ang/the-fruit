package object

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type Bucket struct {
	client *s3.Client
	name   string
	worker *uploadWorker
}

func FromEnv() (*Bucket, error) {
	endpoint, name := os.Getenv("S3_ENDPOINT"), os.Getenv("S3_BUCKET_NAME")
	id, secret := os.Getenv("S3_ACCESS_KEY_ID"), os.Getenv("S3_SECRET_ACCESS_KEY")
	if endpoint == "" && name == "" && id == "" && secret == "" {
		return workerFromEnv()
	}
	if os.Getenv("R2_UPLOAD_URL") != "" || os.Getenv("R2_UPLOAD_TOKEN") != "" {
		return nil, errors.New("choose either S3 or an R2 upload worker")
	}
	region := os.Getenv("S3_REGION")
	style, err := strconv.ParseBool(os.Getenv("S3_FORCE_PATH_STYLE"))
	u, parseErr := url.Parse(endpoint)
	if err != nil || parseErr != nil || name == "" || id == "" || secret == "" || region == "" ||
		u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback())) {
		return nil, errors.New("invalid S3 upload configuration")
	}
	return &Bucket{name: name, client: s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint), Region: region, UsePathStyle: style,
		Credentials:                credentials.NewStaticCredentialsProvider(id, secret, ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
	})}, nil
}

func (b *Bucket) Put(ctx context.Context, key, mime string, data []byte) error {
	if b.worker != nil {
		return b.worker.put(ctx, key, mime, data)
	}
	_, err := b.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &b.name, Key: &key, Body: bytes.NewReader(data), ContentType: &mime,
		IfNoneMatch: aws.String("*"),
	})
	return err
}

func (b *Bucket) Delete(ctx context.Context, key string) error {
	if b.worker != nil {
		// The upload-only worker cannot delete. Let the caller log the orphan key.
		return errors.ErrUnsupported
	}
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.name, Key: &key})
	return err
}
