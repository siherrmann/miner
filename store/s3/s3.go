// Package s3 is the store.Store of a key prefix in an S3-compatible bucket
// (SeaweedFS, AWS, Ceph, R2, ...). A file p lives under the key <Root>/<p>.
// Folders are implicit in the "/" of the keys; an empty folder is kept alive
// by a zero-byte marker key <Root>/<dir>/, which is never shown as a file.
//
// Library choice: aws-sdk-go-v2/service/s3, the official client, which talks
// to any S3-compatible server through BaseEndpoint and path-style addressing.
package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"github.com/siherrmann/miner/store"
)

// partSize is the size of one part of a multipart upload of WriteFrom, and
// the size up to which a stream goes up as a single PutObject. S3 allows
// 10000 parts, so a stream may be 80 GiB; it is buffered one part at a time.
const partSize = 8 << 20

// Config describes an S3-compatible endpoint and the place of the store in it.
// It holds no secret: credentials come from Credentials or, when that is nil,
// from the standard AWS chain (AWS_ACCESS_KEY_ID / AWS_SECRET_ACCESS_KEY,
// AWS_PROFILE and the shared files, SSO, the instance role, ...).
type Config struct {
	Endpoint    string                  // e.g. http://127.0.0.1:9000 ("" = AWS)
	Region      string                  // "" = the region of the AWS chain, else us-east-1
	Bucket      string                  // bucket of the store
	Root        string                  // key prefix of the store, surrounding slashes are trimmed
	PathStyle   bool                    // true for SeaweedFS and most self-hosted servers
	Credentials aws.CredentialsProvider // nil = the standard AWS chain
}

// Store is a store.Store backed by an S3-compatible bucket.
type Store struct {
	client   *awss3.Client
	bucket   string
	root     string // key prefix, no slashes at the ends
	pageSize int32  // ListObjectsV2 page size, 0 = server default (tests force pagination)
}

var _ store.Store = (*Store)(nil)

// New builds a store for cfg, loading the AWS chain for what cfg leaves open.
// Request checksums are only computed when the API requires them, which is
// what third-party S3 servers expect. Nothing is sent before the first call.
func New(ctx context.Context, cfg Config) (*Store, error) {
	if cfg.Bucket == "" {
		return nil, fmt.Errorf("s3: %w: no bucket", store.ErrBadPath)
	}
	aw, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("s3: load the AWS configuration: %w", err)
	}
	if cfg.Region != "" {
		aw.Region = cfg.Region
	}
	if aw.Region == "" {
		aw.Region = "us-east-1"
	}
	if cfg.Credentials != nil {
		aw.Credentials = cfg.Credentials
	}
	client := awss3.NewFromConfig(aw, func(o *awss3.Options) {
		o.UsePathStyle = cfg.PathStyle
		o.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		o.ResponseChecksumValidation = aws.ResponseChecksumValidationWhenRequired
		if cfg.Endpoint != "" {
			o.BaseEndpoint = aws.String(cfg.Endpoint)
		}
	})
	return &Store{client: client, bucket: cfg.Bucket, root: strings.Trim(cfg.Root, "/")}, nil
}

// Close implements store.Store; the client holds nothing that needs a release.
func (s *Store) Close() error { return nil }

// EnsureBucket creates the bucket if it does not exist (tests, first setup).
func (s *Store) EnsureBucket(ctx context.Context) error {
	if _, err := s.client.HeadBucket(ctx, &awss3.HeadBucketInput{Bucket: aws.String(s.bucket)}); err == nil {
		return nil
	}
	if _, err := s.client.CreateBucket(ctx, &awss3.CreateBucketInput{Bucket: aws.String(s.bucket)}); err != nil {
		return fmt.Errorf("s3: create bucket %s: %w", s.bucket, err)
	}
	return nil
}

// key returns the object key of the file p.
func (s *Store) key(p string) string {
	if s.root == "" {
		return p
	}
	return s.root + "/" + p
}

// prefix returns the key prefix of everything below the folder dir.
func (s *Store) prefix(dir string) string {
	if dir == "" {
		if s.root == "" {
			return ""
		}
		return s.root + "/"
	}
	return s.key(dir) + "/"
}

// parent returns the folder holding p ("" for a top-level entry).
func parent(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// join appends rel to dir.
func join(dir, rel string) string {
	if dir == "" {
		return rel
	}
	return dir + "/" + rel
}

// hasCode reports whether err is an S3 answer with one of codes.
func hasCode(err error, codes ...string) bool {
	var api smithy.APIError
	if !errors.As(err, &api) {
		return false
	}
	for _, c := range codes {
		if api.ErrorCode() == c {
			return true
		}
	}
	return false
}

// isNotFound reports whether err is the S3 answer for a missing key; servers
// differ in the code they send.
func isNotFound(err error) bool { return hasCode(err, "NotFound", "NoSuchKey", "404") }

// etag is an S3 ETag without its quotes, the Version of a file: it changes
// with the content (an MD5 for a single PUT, a hash of the parts' hashes for
// a multipart upload).
func etag(s *string) string { return strings.Trim(aws.ToString(s), `"`) }

// modTime truncates to seconds: HEAD reports seconds, LIST milliseconds, and
// both views must agree.
func modTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Second)
}

// listing is one ListObjectsV2 walk below a prefix.
type listing struct {
	files   []store.Entry // keys not ending in "/", Path relative to the prefix
	markers []string      // folder marker keys, relative, without the trailing "/" ("" = the prefix's own marker)
	dirs    []string      // common prefixes, relative, without the trailing "/"
}

// empty reports whether the walk found no key at all.
func (l listing) empty() bool { return len(l.files)+len(l.markers)+len(l.dirs) == 0 }

// list walks every page below prefix; delimited lists only one level. With
// limit > 0 it stops after the first page.
func (s *Store) list(ctx context.Context, prefix string, delimited bool, limit int32) (listing, error) {
	in := &awss3.ListObjectsV2Input{Bucket: aws.String(s.bucket), Prefix: aws.String(prefix)}
	if delimited {
		in.Delimiter = aws.String("/")
	}
	if limit > 0 {
		in.MaxKeys = aws.Int32(limit)
	} else if s.pageSize > 0 {
		in.MaxKeys = aws.Int32(s.pageSize)
	}
	var out listing
	p := awss3.NewListObjectsV2Paginator(s.client, in)
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return listing{}, fmt.Errorf("s3: list %s: %w", prefix, err)
		}
		for _, o := range page.Contents {
			rel := strings.TrimPrefix(aws.ToString(o.Key), prefix)
			if rel == "" || strings.HasSuffix(rel, "/") {
				out.markers = append(out.markers, strings.TrimSuffix(rel, "/"))
				continue
			}
			out.files = append(out.files, store.Entry{Path: rel, Size: aws.ToInt64(o.Size), ModTime: modTime(o.LastModified), Version: etag(o.ETag)})
		}
		for _, cp := range page.CommonPrefixes {
			out.dirs = append(out.dirs, strings.TrimSuffix(strings.TrimPrefix(aws.ToString(cp.Prefix), prefix), "/"))
		}
		if limit > 0 {
			break
		}
	}
	return out, nil
}

// dirExists reports whether any key lies below dir (a marker included).
func (s *Store) dirExists(ctx context.Context, dir string) (bool, error) {
	if dir == "" {
		return true, nil
	}
	l, err := s.list(ctx, s.prefix(dir), false, 1)
	if err != nil {
		return false, err
	}
	return !l.empty(), nil
}

// List implements store.Store.
func (s *Store) List(ctx context.Context, dir string, recursive bool) ([]store.Entry, error) {
	dir, err := store.Clean(dir)
	if err != nil {
		return nil, err
	}
	l, err := s.list(ctx, s.prefix(dir), !recursive, 0)
	if err != nil {
		return nil, err
	}
	if dir != "" && l.empty() {
		return nil, fmt.Errorf("%w: %s", store.ErrNotFound, dir)
	}
	seen := map[string]bool{}
	out := []store.Entry{}
	addDir := func(rel string) {
		// The folder and, for recursive walks, every folder above it.
		for rel != "" && !seen[rel] {
			seen[rel] = true
			out = append(out, store.Entry{Path: join(dir, rel), Dir: true})
			if !recursive {
				return
			}
			rel = parent(rel)
		}
	}
	for _, f := range l.files {
		rel := f.Path
		f.Path = join(dir, rel)
		out = append(out, f)
		if recursive {
			addDir(parent(rel))
		}
	}
	for _, m := range l.markers {
		addDir(m)
	}
	for _, d := range l.dirs {
		addDir(d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// Stat implements store.Store.
func (s *Store) Stat(ctx context.Context, p string) (store.Entry, error) {
	p, err := store.Clean(p)
	if err != nil {
		return store.Entry{}, err
	}
	if p == "" {
		return store.Entry{Dir: true}, nil
	}
	h, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key(p))})
	if err == nil {
		e := store.Entry{Path: p, Size: aws.ToInt64(h.ContentLength), ModTime: modTime(h.LastModified), Version: etag(h.ETag)}
		if e.Size == 0 {
			// Some servers (SeaweedFS) answer HEAD for a folder; a folder wins
			// over an empty object of the same name.
			if ok, derr := s.dirExists(ctx, p); derr == nil && ok {
				return store.Entry{Path: p, Dir: true}, nil
			}
		}
		return e, nil
	}
	if !isNotFound(err) {
		return store.Entry{}, fmt.Errorf("s3: head %s: %w", p, err)
	}
	ok, err := s.dirExists(ctx, p)
	if err != nil {
		return store.Entry{}, err
	}
	if !ok {
		return store.Entry{}, fmt.Errorf("%w: %s", store.ErrNotFound, p)
	}
	return store.Entry{Path: p, Dir: true}, nil
}

// Read implements store.Store.
func (s *Store) Read(ctx context.Context, p string) ([]byte, error) {
	r, err := s.Open(ctx, p)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("s3: read %s: %w", p, err)
	}
	return data, nil
}

// Open implements store.Store; the reader is the body of the GetObject
// answer.
func (s *Store) Open(ctx context.Context, p string) (io.ReadCloser, error) {
	p, err := store.CleanFile(p)
	if err != nil {
		return nil, err
	}
	out, err := s.client.GetObject(ctx, &awss3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key(p))})
	if isNotFound(err) {
		return nil, fmt.Errorf("%w: %s", store.ErrNotFound, p)
	}
	if err != nil {
		return nil, fmt.Errorf("s3: get %s: %w", p, err)
	}
	return out.Body, nil
}

// put stores data under key; with ifNoneMatch only when the key does not
// exist yet.
func (s *Store) put(ctx context.Context, key string, data []byte, ifNoneMatch bool) error {
	in := &awss3.PutObjectInput{
		Bucket:        aws.String(s.bucket),
		Key:           aws.String(key),
		Body:          bytes.NewReader(data),
		ContentLength: aws.Int64(int64(len(data))),
	}
	if ifNoneMatch {
		in.IfNoneMatch = aws.String("*")
	}
	_, err := s.client.PutObject(ctx, in)
	// ConditionalRequestConflict is a conditional put racing another one for
	// the key: that other one is the creator, as with a lock taken meanwhile.
	if ifNoneMatch && hasCode(err, "PreconditionFailed", "ConditionalRequestConflict") {
		return fmt.Errorf("%w: %s", store.ErrExists, key)
	}
	if err != nil {
		return fmt.Errorf("s3: put %s: %w", key, err)
	}
	return nil
}

// Write implements store.Store with one PutObject, which S3 applies
// atomically. Parent folders need no objects of their own.
func (s *Store) Write(ctx context.Context, p string, data []byte) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	return s.put(ctx, s.key(p), data, false)
}

// WriteFrom implements store.Store. A stream of up to partSize bytes goes up
// as one PutObject, a longer one as a multipart upload, which S3 makes
// visible only when it is completed.
func (s *Store) WriteFrom(ctx context.Context, p string, r io.Reader) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	buf := make([]byte, partSize)
	n, err := io.ReadFull(r, buf)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return s.put(ctx, s.key(p), buf[:n], false)
	}
	if err != nil {
		return fmt.Errorf("s3: write %s: %w", p, err)
	}
	return s.multipart(ctx, s.key(p), buf, r)
}

// multipart uploads first, a full part, and the rest of r as the parts of
// one upload, and aborts the upload when anything fails so no parts are left
// behind.
func (s *Store) multipart(ctx context.Context, key string, first []byte, r io.Reader) error {
	up, err := s.client.CreateMultipartUpload(ctx, &awss3.CreateMultipartUploadInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil {
		return fmt.Errorf("s3: start the upload of %s: %w", key, err)
	}
	parts, err := s.uploadParts(ctx, key, up.UploadId, first, r)
	if err == nil {
		_, err = s.client.CompleteMultipartUpload(ctx, &awss3.CompleteMultipartUploadInput{
			Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: up.UploadId,
			MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
		})
	}
	if err == nil {
		return nil
	}
	// The upload failed anyway; aborting is the cleanup, with a context of its
	// own because ctx may be the reason it failed.
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if _, aerr := s.client.AbortMultipartUpload(actx, &awss3.AbortMultipartUploadInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: up.UploadId,
	}); aerr != nil {
		return fmt.Errorf("s3: upload %s: %w (abort: %w)", key, err, aerr)
	}
	return fmt.Errorf("s3: upload %s: %w", key, err)
}

// uploadParts uploads buf, which holds a full part, and then the rest of r,
// reusing buf for every part.
func (s *Store) uploadParts(ctx context.Context, key string, id *string, buf []byte, r io.Reader) ([]types.CompletedPart, error) {
	var parts []types.CompletedPart
	n := len(buf)
	for num := int32(1); ; num++ {
		out, err := s.client.UploadPart(ctx, &awss3.UploadPartInput{
			Bucket: aws.String(s.bucket), Key: aws.String(key), UploadId: id, PartNumber: aws.Int32(num),
			Body: bytes.NewReader(buf[:n]), ContentLength: aws.Int64(int64(n)),
		})
		if err != nil {
			return nil, fmt.Errorf("part %d: %w", num, err)
		}
		parts = append(parts, types.CompletedPart{ETag: out.ETag, PartNumber: aws.Int32(num)})
		n, err = io.ReadFull(r, buf)
		if errors.Is(err, io.EOF) {
			return parts, nil
		}
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, err
		}
	}
}

// Create implements store.Store with a PutObject conditional on
// "If-None-Match: *": the server refuses it when the key exists, and of
// several at once it accepts one. Like Write it does not look at folders: a
// folder p (keys below p/) does not stop the file p.
func (s *Store) Create(ctx context.Context, p string, data []byte) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	return s.put(ctx, s.key(p), data, true)
}

// keepDir writes the marker of dir so it survives losing its last child, the
// way a folder on disk does.
func (s *Store) keepDir(ctx context.Context, dir string) error {
	if dir == "" {
		return nil
	}
	return s.put(ctx, s.prefix(dir), nil, false)
}

// del removes key; a missing key is not an error.
func (s *Store) del(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	if err != nil && !isNotFound(err) {
		return fmt.Errorf("s3: delete %s: %w", key, err)
	}
	return nil
}

// below returns every key under the folder dir, markers included.
func (s *Store) below(ctx context.Context, dir string) ([]string, error) {
	pre := s.prefix(dir)
	l, err := s.list(ctx, pre, false, 0)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(l.files)+len(l.markers))
	for _, f := range l.files {
		keys = append(keys, pre+f.Path)
	}
	for _, m := range l.markers {
		if m == "" {
			keys = append(keys, pre)
		} else {
			keys = append(keys, pre+m+"/")
		}
	}
	return keys, nil
}

// Delete implements store.Store.
func (s *Store) Delete(ctx context.Context, p string) error {
	p, err := store.CleanFile(p)
	if err != nil {
		return err
	}
	e, err := s.Stat(ctx, p)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if e.Dir {
		keys, err := s.below(ctx, p)
		if err != nil {
			return err
		}
		for _, k := range keys {
			if err := s.del(ctx, k); err != nil {
				return err
			}
		}
	}
	if err := s.del(ctx, s.key(p)); err != nil {
		return err
	}
	return s.keepDir(ctx, parent(p))
}

// copySource is the URL-encoded "<bucket>/<key>" CopyObject expects.
func (s *Store) copySource(key string) string {
	parts := strings.Split(key, "/")
	for i, el := range parts {
		parts[i] = strings.ReplaceAll(url.QueryEscape(el), "+", "%20")
	}
	return s.bucket + "/" + strings.Join(parts, "/")
}

// copy copies the object from to the key to inside the bucket.
func (s *Store) copy(ctx context.Context, from, to string) error {
	_, err := s.client.CopyObject(ctx, &awss3.CopyObjectInput{
		Bucket:     aws.String(s.bucket),
		Key:        aws.String(to),
		CopySource: aws.String(s.copySource(from)),
	})
	if err != nil {
		return fmt.Errorf("s3: copy %s to %s: %w", from, to, err)
	}
	return nil
}

// Move implements store.Store as copy+delete per object, so it is not
// atomic: an interrupted folder move leaves the objects split between both
// names.
func (s *Store) Move(ctx context.Context, from, to string) error {
	from, to, err := store.CleanMove(from, to)
	if err != nil {
		return err
	}
	src, err := s.Stat(ctx, from)
	if err != nil {
		return err
	}
	if _, err := s.Stat(ctx, to); err == nil {
		return fmt.Errorf("%w: %s", store.ErrExists, to)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	if !src.Dir {
		if err := s.copy(ctx, s.key(from), s.key(to)); err != nil {
			return err
		}
		if err := s.del(ctx, s.key(from)); err != nil {
			return err
		}
		return s.keepDir(ctx, parent(from))
	}
	keys, err := s.below(ctx, from)
	if err != nil {
		return err
	}
	oldPre, newPre := s.prefix(from), s.prefix(to)
	for _, k := range keys {
		dst := newPre + strings.TrimPrefix(k, oldPre)
		if strings.HasSuffix(k, "/") {
			// A folder marker is written anew, not copied: SeaweedFS keeps such a
			// key as a directory, and CopyObject of a directory answers NoSuchKey.
			if err := s.put(ctx, dst, nil, false); err != nil {
				return err
			}
			continue
		}
		if err := s.copy(ctx, k, dst); err != nil {
			return err
		}
	}
	for _, k := range keys {
		if err := s.del(ctx, k); err != nil {
			return err
		}
	}
	return s.keepDir(ctx, parent(from))
}

// MkdirAll implements store.Store by writing the folder's marker; parents are
// implicit in the marker's key.
func (s *Store) MkdirAll(ctx context.Context, p string) error {
	p, err := store.Clean(p)
	if err != nil {
		return err
	}
	if p == "" {
		return nil
	}
	e, err := s.Stat(ctx, p)
	if err == nil && !e.Dir {
		return fmt.Errorf("s3: mkdir %s: a file has that name", p)
	}
	if err == nil {
		return nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return s.keepDir(ctx, p)
}
