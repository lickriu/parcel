package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type bucket struct {
	name   *string
	client *s3.Client
	signer *s3.PresignClient
}

func newBucket(name string) (*bucket, error) {
	cfg, err := config.LoadDefaultConfig(context.Background())
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(cfg, func(o *s3.Options) {
		// A browser sends the raw slice. It doesn't know an SDK-specific checksum at signing time.
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.UsePathStyle = os.Getenv("AWS_ENDPOINT_URL_S3") != ""
	})
	return &bucket{aws.String(name), client, s3.NewPresignClient(client)}, nil
}

func objectKey(t *transfer) *string { return aws.String("parcel/" + t.ID) }

func (b *bucket) begin(ctx context.Context, t *transfer) error {
	out, err := b.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket: b.name, Key: objectKey(t), ContentType: aws.String("application/octet-stream"),
		ContentDisposition: aws.String(t.disposition()), CacheControl: aws.String("private, no-store"),
	})
	if err == nil {
		t.UploadID = aws.ToString(out.UploadId)
		t.Bucket = *b.name
	}
	return err
}

func (b *bucket) partURL(ctx context.Context, t *transfer, n int) (string, error) {
	signed, err := b.signer.PresignUploadPart(ctx, &s3.UploadPartInput{
		Bucket: b.name, Key: objectKey(t), UploadId: &t.UploadID,
		PartNumber: aws.Int32(int32(n)), ContentLength: aws.Int64(t.partSize(n)),
	}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", err
	}
	return signed.URL, nil
}

func (b *bucket) finish(ctx context.Context, t *transfer) error {
	pages := s3.NewListPartsPaginator(b.client, &s3.ListPartsInput{Bucket: b.name, Key: objectKey(t), UploadId: &t.UploadID})
	var parts []types.CompletedPart
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, p := range page.Parts {
			n := len(parts) + 1
			if n > t.count() || int(aws.ToInt32(p.PartNumber)) != n || aws.ToInt64(p.Size) != t.partSize(n) || p.ETag == nil {
				return errIncomplete
			}
			parts = append(parts, types.CompletedPart{PartNumber: p.PartNumber, ETag: p.ETag})
		}
	}
	if len(parts) != t.count() {
		return errIncomplete
	}
	_, err := b.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: b.name, Key: objectKey(t), UploadId: &t.UploadID, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	})
	return err
}

func (b *bucket) open(ctx context.Context, t *transfer) (io.ReadCloser, error) {
	out, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: b.name, Key: objectKey(t)})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (b *bucket) download(w http.ResponseWriter, r *http.Request, t *transfer) error {
	// A GET signature isn't valid for HEAD. We already checked the size against
	// every part in S3, so link previews can use the saved metadata.
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Disposition", t.disposition())
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(t.Size, 10))
		w.WriteHeader(http.StatusOK)
		return nil
	}
	// Re-sign on every download so a saved share link survives AWS session credential rotation.
	valid := min(5*time.Minute, time.Until(t.Expires))
	if valid < time.Second {
		http.NotFound(w, r)
		return nil
	}
	signed, err := b.signer.PresignGetObject(r.Context(), &s3.GetObjectInput{
		Bucket: b.name, Key: objectKey(t),
	}, s3.WithPresignExpires(valid))
	if err != nil {
		return err
	}
	http.Redirect(w, r, signed.URL, http.StatusFound)
	return nil
}

func (b *bucket) remove(ctx context.Context, t *transfer) error {
	if !t.Ready {
		_, err := b.client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: b.name, Key: objectKey(t), UploadId: &t.UploadID})
		// The process may have stopped after completing S3 and before saving metadata.
		var missing *types.NoSuchUpload
		if !errors.As(err, &missing) {
			return err
		}
	}
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: b.name, Key: objectKey(t)})
	return err
}
