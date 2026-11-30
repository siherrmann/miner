package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/siherrmann/miner/store"
)

// s3User and s3Pass are the credentials for the test container: SeaweedFS
// without an S3 config accepts any.
const s3User, s3Pass = "kbadmin", "kbadmin-secret"

// endpoint is the URL of the S3 (SeaweedFS) test container TestMain starts.
var endpoint string

// bucketSeq numbers the buckets of the tests, one per store.
var bucketSeq atomic.Int64

// TestMain runs the tests against a disposable S3 (SeaweedFS) container.
func TestMain(m *testing.M) {
	ep, stop, err := startS3(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "s3:", err)
		os.Exit(1)
	}
	endpoint = ep
	code := m.Run()
	stop()
	os.Exit(code)
}

// startS3 starts SeaweedFS with its S3 gateway through testcontainers-go and
// returns its endpoint and the function that removes the container.
func startS3(ctx context.Context) (string, func(), error) {
	ctr, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "chrislusf/seaweedfs:latest",
			ExposedPorts: []string{"8333/tcp"},
			// Every bucket is a collection with volumes of its own: with the default limit of
			// 8 volumes, PutObject fails with 500 after a few dozen buckets.
			Cmd:        []string{"server", "-s3", "-dir=/data", "-volume.max=1000", "-master.volumeSizeLimitMB=64"},
			WaitingFor: wait.ForListeningPort("8333/tcp").WithStartupTimeout(90 * time.Second),
		},
		Started: true,
	})
	stop := func() {
		// The test run is over: a container that cannot be removed is reaped by
		// testcontainers' own reaper, so its error changes nothing here.
		// TerminateContainer accepts a nil container.
		_ = testcontainers.TerminateContainer(ctr)
	}
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("start the S3 test container: %w", err)
	}
	host, err := ctr.Host(ctx)
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("S3 test container: %w", err)
	}
	port, err := ctr.MappedPort(ctx, "8333/tcp")
	if err != nil {
		stop()
		return "", nil, fmt.Errorf("S3 test container: %w", err)
	}
	return fmt.Sprintf("http://%s:%s", host, port.Port()), stop, nil
}

// s3Credentials are s3User and s3Pass as the credentials of a Config.
func s3Credentials() aws.CredentialsProvider {
	return credentials.NewStaticCredentialsProvider(s3User, s3Pass, "")
}

// newStore returns a store with root in a bucket of its own whose every
// listing paginates.
func newStore(t *testing.T, root string) *Store {
	t.Helper()
	s, err := New(t.Context(), Config{Endpoint: endpoint, Credentials: s3Credentials(),
		Bucket: fmt.Sprintf("store-%d", bucketSeq.Add(1)), Root: root, PathStyle: true})
	require.NoError(t, err)
	s.pageSize = 2
	require.NoError(t, s.EnsureBucket(t.Context()))
	return s
}

// eachRoot runs the cases of the store.Store contract against a store below
// a root prefix and against one at the top of its bucket.
func eachRoot(t *testing.T, cases func(t *testing.T, newS func(*testing.T) *Store)) {
	for _, v := range []struct{ name, root string }{{"below a root", "root1"}, {"without a root", ""}} {
		t.Run(v.name, func(t *testing.T) {
			cases(t, func(t *testing.T) *Store { return newStore(t, v.root) })
		})
	}
}

// badPaths leave the store root or name a drive or a network share.
var badPaths = []string{"../x", "a/../../x", `..\x`, "C:/x", `\\server\share`}

// bigSize is the size of the streamed file of the WriteFrom and Open cases:
// big enough that an S3 upload takes more than one multipart part.
const bigSize = 20<<20 + 123

// paths lists the entries' paths with a trailing "/" on folders.
func paths(es []store.Entry) []string {
	out := []string{}
	for _, e := range es {
		if e.Dir {
			out = append(out, e.Path+"/")
		} else {
			out = append(out, e.Path)
		}
	}
	return out
}

// write stores "content of <f>" at every f.
func write(t testing.TB, s store.Store, files ...string) {
	t.Helper()
	for _, f := range files {
		require.NoError(t, s.Write(t.Context(), f, []byte("content of "+f)))
	}
}

// big returns bigSize bytes that are not a repetition of a short pattern, so
// a misplaced part shows.
func big() []byte {
	data := make([]byte, bigSize)
	x := uint32(2463534242)
	for i := range data {
		x ^= x << 13
		x ^= x >> 17
		x ^= x << 5
		data[i] = byte(x)
	}
	return data
}

// errBroken is the error of a reader that breaks off.
var errBroken = errors.New("the reader broke off")

// brokenReader yields its bytes and then fails with errBroken, like a dropped
// download.
func brokenReader(data []byte) io.Reader {
	return io.MultiReader(bytes.NewReader(data), iotest.ErrReader(errBroken))
}

// uploads lists the unfinished multipart uploads of the store's bucket.
func uploads(t *testing.T, s *Store) int {
	t.Helper()
	out, err := s.client.ListMultipartUploads(t.Context(), &awss3.ListMultipartUploadsInput{Bucket: aws.String(s.bucket)})
	require.NoError(t, err)
	return len(out.Uploads)
}

// noAWSConfig points the AWS chain at nothing, so a test sees only what it
// sets itself.
func noAWSConfig(t *testing.T) {
	t.Helper()
	for _, k := range []string{"AWS_REGION", "AWS_DEFAULT_REGION", "AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"} {
		t.Setenv(k, "")
	}
	none := filepath.Join(t.TempDir(), "none")
	t.Setenv("AWS_CONFIG_FILE", none)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", none)
}

// build is New that fails the test on an error.
func build(t *testing.T, cfg Config) *Store {
	t.Helper()
	s, err := New(t.Context(), cfg)
	require.NoError(t, err)
	return s
}

func TestNew(t *testing.T) {
	noAWSConfig(t)
	t.Run("trims the slashes of the root", func(t *testing.T) {
		assert.Equal(t, "r1", build(t, Config{Bucket: "b", Root: "/r1/"}).root)
	})
	t.Run("keeps the bucket", func(t *testing.T) {
		assert.Equal(t, "b", build(t, Config{Bucket: "b"}).bucket)
	})
	t.Run("refuses a store without a bucket", func(t *testing.T) {
		_, err := New(t.Context(), Config{})
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("defaults the region", func(t *testing.T) {
		assert.Equal(t, "us-east-1", build(t, Config{Bucket: "b"}).client.Options().Region)
	})
	t.Run("takes the region of the AWS chain", func(t *testing.T) {
		t.Setenv("AWS_REGION", "eu-central-1")
		assert.Equal(t, "eu-central-1", build(t, Config{Bucket: "b"}).client.Options().Region)
	})
	t.Run("uses the endpoint and path style", func(t *testing.T) {
		o := build(t, Config{Bucket: "b", Endpoint: "http://h:1", Region: "eu", PathStyle: true}).client.Options()
		assert.Equal(t, "http://h:1", aws.ToString(o.BaseEndpoint))
		assert.Equal(t, "eu", o.Region)
		assert.True(t, o.UsePathStyle)
	})
	t.Run("uses the given credentials", func(t *testing.T) {
		c, err := build(t, Config{Bucket: "b", Credentials: s3Credentials()}).client.Options().Credentials.Retrieve(t.Context())
		require.NoError(t, err)
		assert.Equal(t, []string{s3User, s3Pass}, []string{c.AccessKeyID, c.SecretAccessKey})
	})
	t.Run("takes the credentials from the AWS chain", func(t *testing.T) {
		t.Setenv("AWS_ACCESS_KEY_ID", "chain-key")
		t.Setenv("AWS_SECRET_ACCESS_KEY", "chain-secret")
		c, err := build(t, Config{Bucket: "b"}).client.Options().Credentials.Retrieve(t.Context())
		require.NoError(t, err)
		assert.Equal(t, "chain-key", c.AccessKeyID)
	})
}

func TestStore_Close(t *testing.T) {
	t.Run("closing holds no error", func(t *testing.T) {
		assert.NoError(t, newStore(t, "r").Close())
	})
}

func TestStore_EnsureBucket(t *testing.T) {
	t.Run("creates a missing bucket", func(t *testing.T) {
		s := newStore(t, "r")
		_, err := s.client.HeadBucket(t.Context(), &awss3.HeadBucketInput{Bucket: aws.String(s.bucket)})
		assert.NoError(t, err)
	})
	t.Run("an existing bucket is fine", func(t *testing.T) {
		assert.NoError(t, newStore(t, "r").EnsureBucket(t.Context()))
	})
}

func TestStore_key(t *testing.T) {
	t.Run("is below the root", func(t *testing.T) {
		assert.Equal(t, "r1/a/b.md", (&Store{root: "r1"}).key("a/b.md"))
	})
	t.Run("is the path without a root", func(t *testing.T) {
		assert.Equal(t, "a/b.md", (&Store{}).key("a/b.md"))
	})
}

func TestStore_prefix(t *testing.T) {
	t.Run("of the top is the root", func(t *testing.T) { assert.Equal(t, "r1/", (&Store{root: "r1"}).prefix("")) })
	t.Run("of a folder ends in a slash", func(t *testing.T) {
		assert.Equal(t, "r1/a/", (&Store{root: "r1"}).prefix("a"))
	})
	t.Run("of the top without a root is empty", func(t *testing.T) { assert.Equal(t, "", (&Store{}).prefix("")) })
	t.Run("of a folder without a root", func(t *testing.T) { assert.Equal(t, "a/", (&Store{}).prefix("a")) })
}

func TestParent(t *testing.T) {
	t.Run("a top level entry is in the root", func(t *testing.T) { assert.Equal(t, "", parent("a")) })
	t.Run("drops the last element", func(t *testing.T) { assert.Equal(t, "a/b", parent("a/b/c")) })
}

func TestJoin(t *testing.T) {
	t.Run("below the root is the path itself", func(t *testing.T) { assert.Equal(t, "a", join("", "a")) })
	t.Run("appends to a folder", func(t *testing.T) { assert.Equal(t, "a/b", join("a", "b")) })
}

func TestHasCode(t *testing.T) {
	t.Run("matches one of the codes through wrapping", func(t *testing.T) {
		err := fmt.Errorf("wrapped: %w", &smithy.GenericAPIError{Code: "B"})
		assert.True(t, hasCode(err, "A", "B"))
	})
	t.Run("another code does not match", func(t *testing.T) {
		assert.False(t, hasCode(&smithy.GenericAPIError{Code: "C"}, "A", "B"))
	})
	t.Run("a plain error does not match", func(t *testing.T) { assert.False(t, hasCode(errors.New("boom"), "A")) })
	t.Run("no error does not match", func(t *testing.T) { assert.False(t, hasCode(nil, "A")) })
}

func TestIsNotFound(t *testing.T) {
	for _, code := range []string{"NotFound", "NoSuchKey", "404"} {
		t.Run(code+" is not found", func(t *testing.T) {
			assert.True(t, isNotFound(fmt.Errorf("wrapped: %w", &smithy.GenericAPIError{Code: code})))
		})
	}
	t.Run("another API error is not", func(t *testing.T) {
		assert.False(t, isNotFound(&smithy.GenericAPIError{Code: "AccessDenied"}))
	})
	t.Run("a plain error is not", func(t *testing.T) { assert.False(t, isNotFound(errors.New("boom"))) })
}

func TestEtag(t *testing.T) {
	t.Run("drops the quotes", func(t *testing.T) { assert.Equal(t, "abc", etag(aws.String(`"abc"`))) })
	t.Run("nil is empty", func(t *testing.T) { assert.Equal(t, "", etag(nil)) })
}

func TestModTime(t *testing.T) {
	t.Run("truncates to seconds in UTC", func(t *testing.T) {
		in := time.Date(2026, 1, 2, 3, 4, 5, 600_000_000, time.FixedZone("x", 3600))
		assert.Equal(t, time.Date(2026, 1, 2, 2, 4, 5, 0, time.UTC), modTime(&in))
	})
	t.Run("nil is the zero time", func(t *testing.T) { assert.True(t, modTime(nil).IsZero()) })
}

func TestListing_empty(t *testing.T) {
	t.Run("no keys is empty", func(t *testing.T) { assert.True(t, listing{}.empty()) })
	t.Run("a file is not empty", func(t *testing.T) {
		assert.False(t, listing{files: []store.Entry{{}}}.empty())
	})
	t.Run("a marker is not empty", func(t *testing.T) { assert.False(t, listing{markers: []string{""}}.empty()) })
	t.Run("a folder is not empty", func(t *testing.T) { assert.False(t, listing{dirs: []string{"a"}}.empty()) })
}

func TestStore_list(t *testing.T) {
	s := newStore(t, "r")
	write(t, s, "a/x.md", "a/b/y.md", "a/c.md")
	require.NoError(t, s.MkdirAll(t.Context(), "a/e"))

	t.Run("walks every page below the prefix", func(t *testing.T) {
		l, err := s.list(t.Context(), s.prefix("a"), false, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"x.md", "b/y.md", "c.md"}, paths(l.files))
		assert.Equal(t, []string{"e"}, l.markers)
		assert.Empty(t, l.dirs)
	})
	t.Run("delimited lists one level", func(t *testing.T) {
		l, err := s.list(t.Context(), s.prefix("a"), true, 0)
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"x.md", "c.md"}, paths(l.files))
		assert.ElementsMatch(t, []string{"b", "e"}, l.dirs)
	})
	t.Run("a limit stops after the first page", func(t *testing.T) {
		l, err := s.list(t.Context(), s.prefix("a"), false, 1)
		require.NoError(t, err)
		assert.Len(t, l.files, 1)
	})
	t.Run("reports size and version of the files", func(t *testing.T) {
		l, err := s.list(t.Context(), s.prefix("a/b"), false, 0)
		require.NoError(t, err)
		require.Len(t, l.files, 1)
		assert.EqualValues(t, len("content of a/b/y.md"), l.files[0].Size)
		assert.NotEmpty(t, l.files[0].Version)
	})
}

func TestStore_dirExists(t *testing.T) {
	s := newStore(t, "r")
	write(t, s, "a/x.md")
	require.NoError(t, s.MkdirAll(t.Context(), "m"))

	t.Run("the top always exists", func(t *testing.T) {
		ok, err := s.dirExists(t.Context(), "")
		require.NoError(t, err)
		assert.True(t, ok)
	})
	t.Run("a folder with a file exists", func(t *testing.T) {
		ok, err := s.dirExists(t.Context(), "a")
		require.NoError(t, err)
		assert.True(t, ok)
	})
	t.Run("a folder with only its marker exists", func(t *testing.T) {
		ok, err := s.dirExists(t.Context(), "m")
		require.NoError(t, err)
		assert.True(t, ok)
	})
	t.Run("a missing folder does not", func(t *testing.T) {
		ok, err := s.dirExists(t.Context(), "nope")
		require.NoError(t, err)
		assert.False(t, ok)
	})
}

func TestStore_List(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		listed := func(t *testing.T) store.Store {
			s := newS(t)
			write(t, s, "skills/go/SKILL.md", "skills/go/ref/a.md", "skills/py/SKILL.md", "knowledge/x.md", "top.md")
			require.NoError(t, s.MkdirAll(t.Context(), "skills/empty"))
			return s
		}

		t.Run("an empty root lists nothing", func(t *testing.T) {
			s := newS(t)
			l, err := s.List(t.Context(), "", false)
			require.NoError(t, err)
			assert.Empty(t, l)
			l, err = s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Empty(t, l)
		})

		t.Run("a missing folder is not found", func(t *testing.T) {
			_, err := newS(t).List(t.Context(), "nope", false)
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("lists the direct children", func(t *testing.T) {
			s := listed(t)
			l, err := s.List(t.Context(), "", false)
			require.NoError(t, err)
			assert.Equal(t, []string{"knowledge/", "skills/", "top.md"}, paths(l))
			l, err = s.List(t.Context(), "skills", false)
			require.NoError(t, err)
			assert.Equal(t, []string{"skills/empty/", "skills/go/", "skills/py/"}, paths(l))
		})

		t.Run("lists everything below a folder recursively", func(t *testing.T) {
			l, err := listed(t).List(t.Context(), "skills/", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"skills/empty/", "skills/go/", "skills/go/SKILL.md", "skills/go/ref/",
				"skills/go/ref/a.md", "skills/py/", "skills/py/SKILL.md"}, paths(l))
		})

		t.Run("the whole tree is sorted and agrees with Stat", func(t *testing.T) {
			s := listed(t)
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Len(t, l, 11)
			assert.IsIncreasing(t, paths(l))
			for _, e := range l {
				if !e.Dir {
					assert.NotEmpty(t, e.Version, e.Path)
					st, err := s.Stat(t.Context(), e.Path)
					require.NoError(t, err)
					assert.Equal(t, st, e, "List and Stat agree")
				}
			}
		})

		t.Run("an empty folder lists nothing", func(t *testing.T) {
			l, err := listed(t).List(t.Context(), "skills/empty", true)
			require.NoError(t, err)
			assert.Empty(t, l)
		})

		t.Run("a missing subfolder is not found", func(t *testing.T) {
			_, err := listed(t).List(t.Context(), "skills/nope", false)
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("a file is not a folder", func(t *testing.T) {
			_, err := listed(t).List(t.Context(), "top.md", false)
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range badPaths {
				_, err := s.List(t.Context(), p, false)
				assert.ErrorIs(t, err, store.ErrBadPath, p)
			}
		})
	})

	t.Run("roots do not see each other", func(t *testing.T) {
		a := newStore(t, "alice")
		b := &Store{client: a.client, bucket: a.bucket, root: "alice2"}
		require.NoError(t, a.Write(t.Context(), "x.md", []byte("secret")))
		l, err := b.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Empty(t, l)
		l, err = a.List(t.Context(), "", true)
		require.NoError(t, err)
		assert.Equal(t, []string{"x.md"}, paths(l))
	})
}

func TestStore_Stat(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("the root is a folder", func(t *testing.T) {
			e, err := newS(t).Stat(t.Context(), "")
			require.NoError(t, err)
			assert.True(t, e.Dir)
		})

		t.Run("describes a file", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "skills/go/SKILL.md", []byte("# Go")))
			e, err := s.Stat(t.Context(), "skills/go/SKILL.md")
			require.NoError(t, err)
			assert.Equal(t, "skills/go/SKILL.md", e.Path)
			assert.False(t, e.Dir)
			assert.EqualValues(t, 4, e.Size)
			assert.NotEmpty(t, e.Version)
			assert.False(t, e.ModTime.IsZero())
		})

		t.Run("describes a folder without a version", func(t *testing.T) {
			s := newS(t)
			write(t, s, "skills/go/SKILL.md")
			d, err := s.Stat(t.Context(), "skills/go")
			require.NoError(t, err)
			assert.True(t, d.Dir)
			assert.Equal(t, "", d.Version)
		})

		t.Run("describes an empty file", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "dir/empty.txt", nil))
			e, err := s.Stat(t.Context(), "dir/empty.txt")
			require.NoError(t, err)
			assert.False(t, e.Dir)
			assert.EqualValues(t, 0, e.Size)
		})

		t.Run("a missing path is not found", func(t *testing.T) {
			s := newS(t)
			write(t, s, "skills/go/SKILL.md")
			_, err := s.Stat(t.Context(), "skills/rust")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range badPaths {
				_, err := s.Stat(t.Context(), p)
				assert.ErrorIs(t, err, store.ErrBadPath, p)
			}
		})
	})
}

func TestStore_Read(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("returns the bytes written", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), `skills\go\SKILL.md`, []byte("# Go")))
			got, err := s.Read(t.Context(), "/skills/go/SKILL.md")
			require.NoError(t, err)
			assert.Equal(t, "# Go", string(got))
		})

		t.Run("an empty file reads empty", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "dir/empty.txt", nil))
			got, err := s.Read(t.Context(), "dir/empty.txt")
			require.NoError(t, err)
			assert.Empty(t, got)
		})

		t.Run("a missing file is not found", func(t *testing.T) {
			_, err := newS(t).Read(t.Context(), "skills/rust/SKILL.md")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("a folder is not readable", func(t *testing.T) {
			s := newS(t)
			write(t, s, "skills/go/SKILL.md")
			_, err := s.Read(t.Context(), "skills/go")
			assert.Error(t, err)
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range badPaths {
				_, err := s.Read(t.Context(), p)
				assert.ErrorIs(t, err, store.ErrBadPath, p)
			}
		})
	})
}

func TestStore_Open(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("streams the bytes written", func(t *testing.T) {
			s := newS(t)
			data := big()
			require.NoError(t, s.Write(t.Context(), "rows/big.bin", data))
			r, err := s.Open(t.Context(), "rows/big.bin")
			require.NoError(t, err)
			got, err := io.ReadAll(r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			assert.True(t, bytes.Equal(data, got), "the streamed bytes are the written ones")
		})

		t.Run("an empty file streams nothing", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "e", nil))
			r, err := s.Open(t.Context(), "e")
			require.NoError(t, err)
			got, err := io.ReadAll(r)
			require.NoError(t, err)
			require.NoError(t, r.Close())
			assert.Empty(t, got)
		})

		t.Run("a missing file is not found", func(t *testing.T) {
			_, err := newS(t).Open(t.Context(), "nope")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("a folder is not openable", func(t *testing.T) {
			s := newS(t)
			write(t, s, "d/x.md")
			r, err := s.Open(t.Context(), "d")
			if err == nil {
				_, err = io.ReadAll(r)
				require.NoError(t, r.Close())
			}
			assert.Error(t, err)
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range append(badPaths, "") {
				_, err := s.Open(t.Context(), p)
				assert.ErrorIs(t, err, store.ErrBadPath, p)
			}
		})
	})
}

func TestStore_put(t *testing.T) {
	t.Run("stores the bytes under the key", func(t *testing.T) {
		s := newStore(t, "r")
		require.NoError(t, s.put(t.Context(), s.key("k.md"), []byte("v"), false))
		got, err := s.Read(t.Context(), "k.md")
		require.NoError(t, err)
		assert.Equal(t, "v", string(got))
	})
	t.Run("replaces an existing key", func(t *testing.T) {
		s := newStore(t, "r")
		require.NoError(t, s.put(t.Context(), s.key("k.md"), []byte("v"), false))
		require.NoError(t, s.put(t.Context(), s.key("k.md"), []byte("w"), false))
		got, err := s.Read(t.Context(), "k.md")
		require.NoError(t, err)
		assert.Equal(t, "w", string(got))
	})
	t.Run("the server refuses a conditional put onto an existing key", func(t *testing.T) {
		s := newStore(t, "r")
		require.NoError(t, s.put(t.Context(), s.key("k.md"), []byte("v"), true))
		_, err := s.client.PutObject(t.Context(), &awss3.PutObjectInput{Bucket: aws.String(s.bucket),
			Key: aws.String(s.key("k.md")), Body: bytes.NewReader([]byte("w")), IfNoneMatch: aws.String("*")})
		assert.True(t, hasCode(err, "PreconditionFailed"), "412 Precondition Failed, got %v", err)
		assert.ErrorIs(t, s.put(t.Context(), s.key("k.md"), []byte("w"), true), store.ErrExists)
		got, err := s.Read(t.Context(), "k.md")
		require.NoError(t, err)
		assert.Equal(t, "v", string(got))
	})
}

func TestStore_Write(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("creates the parent folders", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/b/c.md")
			e, err := s.Stat(t.Context(), "a/b")
			require.NoError(t, err)
			assert.True(t, e.Dir)
		})

		t.Run("overwriting changes the bytes and the version", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "a.md", []byte("one")))
			e1, err := s.Stat(t.Context(), "a.md")
			require.NoError(t, err)
			require.NoError(t, s.Write(t.Context(), "a.md", []byte("two!")))
			e2, err := s.Stat(t.Context(), "a.md")
			require.NoError(t, err)
			assert.NotEqual(t, e1.Version, e2.Version)
			assert.EqualValues(t, 4, e2.Size)
			got, err := s.Read(t.Context(), "a.md")
			require.NoError(t, err)
			assert.Equal(t, "two!", string(got))
		})

		t.Run("overwriting with as many other bytes changes the version", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Write(t.Context(), "a.md", []byte("one")))
			e1, err := s.Stat(t.Context(), "a.md")
			require.NoError(t, err)
			require.NoError(t, s.Write(t.Context(), "a.md", []byte("two")))
			e2, err := s.Stat(t.Context(), "a.md")
			require.NoError(t, err)
			assert.NotEqual(t, e1.Version, e2.Version)
		})

		t.Run("leaves nothing but the file", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/x.md", "a/x.md")
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"a/", "a/x.md"}, paths(l))
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range badPaths {
				assert.ErrorIs(t, s.Write(t.Context(), p, nil), store.ErrBadPath, p)
			}
		})

		t.Run("the root is not a file", func(t *testing.T) {
			assert.ErrorIs(t, newS(t).Write(t.Context(), "/", []byte("x")), store.ErrBadPath)
		})
	})

	t.Run("parent folders need no objects", func(t *testing.T) {
		s := newStore(t, "r")
		write(t, s, "a/b/c.md")
		l, err := s.list(t.Context(), s.prefix(""), false, 0)
		require.NoError(t, err)
		assert.Equal(t, []string{"a/b/c.md"}, paths(l.files))
		assert.Empty(t, l.markers)
	})
}

func TestStore_WriteFrom(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("stores a big stream", func(t *testing.T) {
			s := newS(t)
			data := big()
			require.NoError(t, s.WriteFrom(t.Context(), "rows/big.bin", bytes.NewReader(data)))
			got, err := s.Read(t.Context(), "rows/big.bin")
			require.NoError(t, err)
			assert.True(t, bytes.Equal(data, got), "the stored bytes are the streamed ones")
			e, err := s.Stat(t.Context(), "rows/big.bin")
			require.NoError(t, err)
			assert.EqualValues(t, bigSize, e.Size)
		})

		t.Run("stores a small stream", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.WriteFrom(t.Context(), "a/s.md", bytes.NewReader([]byte("small"))))
			got, err := s.Read(t.Context(), "a/s.md")
			require.NoError(t, err)
			assert.Equal(t, "small", string(got))
		})

		t.Run("an empty stream is an empty file", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.WriteFrom(t.Context(), "e", bytes.NewReader(nil)))
			e, err := s.Stat(t.Context(), "e")
			require.NoError(t, err)
			assert.False(t, e.Dir)
			assert.EqualValues(t, 0, e.Size)
		})

		t.Run("replaces the file", func(t *testing.T) {
			s := newS(t)
			write(t, s, "x")
			require.NoError(t, s.WriteFrom(t.Context(), "x", bytes.NewReader([]byte("new"))))
			got, err := s.Read(t.Context(), "x")
			require.NoError(t, err)
			assert.Equal(t, "new", string(got))
		})

		t.Run("a stream that breaks off keeps the old file and leaves nothing", func(t *testing.T) {
			s := newS(t)
			write(t, s, "d/x")
			for _, n := range []int{10, bigSize} {
				err := s.WriteFrom(t.Context(), "d/x", brokenReader(big()[:n]))
				assert.ErrorIs(t, err, errBroken, n)
				err = s.WriteFrom(t.Context(), "d/new", brokenReader(big()[:n]))
				assert.ErrorIs(t, err, errBroken, n)
			}
			got, err := s.Read(t.Context(), "d/x")
			require.NoError(t, err)
			assert.Equal(t, "content of d/x", string(got))
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"d/", "d/x"}, paths(l))
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range append(badPaths, "") {
				assert.ErrorIs(t, s.WriteFrom(t.Context(), p, bytes.NewReader(nil)), store.ErrBadPath, p)
			}
		})
	})

	t.Run("a stream of exactly one part is one object", func(t *testing.T) {
		s := newStore(t, "r")
		data := big()[:partSize]
		require.NoError(t, s.WriteFrom(t.Context(), "p", bytes.NewReader(data)))
		got, err := s.Read(t.Context(), "p")
		require.NoError(t, err)
		assert.True(t, bytes.Equal(data, got))
	})
	t.Run("a broken big stream leaves no unfinished upload", func(t *testing.T) {
		s := newStore(t, "r")
		r := io.MultiReader(bytes.NewReader(big()), iotest.ErrReader(errors.New("broken")))
		require.Error(t, s.WriteFrom(t.Context(), "p", r))
		assert.Equal(t, 0, uploads(t, s))
	})
}

func TestStore_multipart(t *testing.T) {
	t.Run("uploads the first part and the rest as one object", func(t *testing.T) {
		s := newStore(t, "r")
		data := big()
		first := append([]byte{}, data[:partSize]...)
		require.NoError(t, s.multipart(t.Context(), s.key("m"), first, bytes.NewReader(data[partSize:])))
		got, err := s.Read(t.Context(), "m")
		require.NoError(t, err)
		assert.True(t, bytes.Equal(data, got))
		assert.Equal(t, 0, uploads(t, s))
	})
	t.Run("a done context aborts the upload", func(t *testing.T) {
		s := newStore(t, "r")
		ctx, cancel := context.WithCancel(t.Context())
		r := io.MultiReader(bytes.NewReader(make([]byte, partSize)), iotest.ErrReader(errors.New("x")))
		first := make([]byte, partSize)
		// The upload starts with a live context and loses it during the first part.
		cancelling := readerFunc(func(p []byte) (int, error) { cancel(); return r.Read(p) })
		assert.Error(t, s.multipart(ctx, s.key("m"), first, cancelling))
		assert.Equal(t, 0, uploads(t, s))
		_, err := s.Stat(t.Context(), "m")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
}

// readerFunc is an io.Reader made of a function.
type readerFunc func([]byte) (int, error)

// Read implements io.Reader.
func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestStore_uploadParts(t *testing.T) {
	t.Run("uploads full parts and the short last one in order", func(t *testing.T) {
		s := newStore(t, "r")
		up, err := s.client.CreateMultipartUpload(t.Context(), &awss3.CreateMultipartUploadInput{
			Bucket: aws.String(s.bucket), Key: aws.String(s.key("u"))})
		require.NoError(t, err)
		data := big()
		buf := append([]byte{}, data[:partSize]...)
		parts, err := s.uploadParts(t.Context(), s.key("u"), up.UploadId, buf, bytes.NewReader(data[partSize:]))
		require.NoError(t, err)
		require.Len(t, parts, 3)
		for i, p := range parts {
			assert.EqualValues(t, i+1, aws.ToInt32(p.PartNumber))
			assert.NotEmpty(t, aws.ToString(p.ETag))
		}
		_, err = s.client.AbortMultipartUpload(t.Context(), &awss3.AbortMultipartUploadInput{
			Bucket: aws.String(s.bucket), Key: aws.String(s.key("u")), UploadId: up.UploadId})
		require.NoError(t, err)
	})
	t.Run("an unknown upload is an error", func(t *testing.T) {
		s := newStore(t, "r")
		_, err := s.uploadParts(t.Context(), s.key("u"), aws.String("nope"), make([]byte, 10), bytes.NewReader(nil))
		assert.Error(t, err)
	})
}

func TestStore_Create(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("creates a missing file and its parents", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Create(t.Context(), "locks/index.lock", []byte("pid 1")))
			got, err := s.Read(t.Context(), "locks/index.lock")
			require.NoError(t, err)
			assert.Equal(t, "pid 1", string(got))
		})

		t.Run("an existing file is not replaced", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Create(t.Context(), "l", []byte("first")))
			assert.ErrorIs(t, s.Create(t.Context(), "l", []byte("second")), store.ErrExists)
			got, err := s.Read(t.Context(), "l")
			require.NoError(t, err)
			assert.Equal(t, "first", string(got))
		})

		t.Run("a file of Write counts as existing", func(t *testing.T) {
			s := newS(t)
			write(t, s, "l")
			assert.ErrorIs(t, s.Create(t.Context(), "l", nil), store.ErrExists)
		})

		t.Run("succeeds again after the file is deleted", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Create(t.Context(), "l", []byte("a")))
			require.NoError(t, s.Delete(t.Context(), "l"))
			assert.NoError(t, s.Create(t.Context(), "l", []byte("b")))
		})

		t.Run("of many at once exactly one wins", func(t *testing.T) {
			s := newS(t)
			const n = 16
			errs := make([]error, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Go(func() { errs[i] = s.Create(t.Context(), "l", []byte{byte(i)}) })
			}
			wg.Wait()
			won := -1
			for i, err := range errs {
				if err == nil {
					assert.Equal(t, -1, won, "a second winner")
					won = i
					continue
				}
				assert.ErrorIs(t, err, store.ErrExists)
			}
			require.NotEqual(t, -1, won, "a winner")
			got, err := s.Read(t.Context(), "l")
			require.NoError(t, err)
			assert.Equal(t, []byte{byte(won)}, got, "the file holds the winner's bytes")
		})

		t.Run("leaves nothing but the file", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.Create(t.Context(), "a/l", nil))
			require.ErrorIs(t, s.Create(t.Context(), "a/l", nil), store.ErrExists)
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"a/", "a/l"}, paths(l))
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			s := newS(t)
			for _, p := range append(badPaths, "") {
				assert.ErrorIs(t, s.Create(t.Context(), p, nil), store.ErrBadPath, p)
			}
		})
	})
}

func TestStore_keepDir(t *testing.T) {
	t.Run("writes the marker of the folder", func(t *testing.T) {
		s := newStore(t, "r")
		require.NoError(t, s.keepDir(t.Context(), "a/b"))
		l, err := s.list(t.Context(), s.prefix(""), false, 0)
		require.NoError(t, err)
		assert.Equal(t, []string{"a/b"}, l.markers)
	})
	t.Run("the top needs no marker", func(t *testing.T) {
		s := newStore(t, "r")
		require.NoError(t, s.keepDir(t.Context(), ""))
		l, err := s.list(t.Context(), s.prefix(""), false, 0)
		require.NoError(t, err)
		assert.True(t, l.empty())
	})
}

func TestStore_del(t *testing.T) {
	t.Run("removes the key", func(t *testing.T) {
		s := newStore(t, "r")
		write(t, s, "x.md")
		require.NoError(t, s.del(t.Context(), s.key("x.md")))
		_, err := s.Read(t.Context(), "x.md")
		assert.ErrorIs(t, err, store.ErrNotFound)
	})
	t.Run("a missing key is not an error", func(t *testing.T) {
		s := newStore(t, "r")
		assert.NoError(t, s.del(t.Context(), s.key("nope")))
	})
}

func TestStore_below(t *testing.T) {
	t.Run("returns every key below the folder, markers included", func(t *testing.T) {
		s := newStore(t, "r")
		write(t, s, "a/x.md", "a/b/y.md", "ab.md")
		require.NoError(t, s.MkdirAll(t.Context(), "a/e"))
		require.NoError(t, s.keepDir(t.Context(), "a"))
		keys, err := s.below(t.Context(), "a")
		require.NoError(t, err)
		assert.ElementsMatch(t, []string{"r/a/x.md", "r/a/b/y.md", "r/a/e/", "r/a/"}, keys)
	})
}

func TestStore_Delete(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		filled := func(t *testing.T) store.Store {
			s := newS(t)
			write(t, s, "d/one.md", "d/sub/two.md", "d/sub/deeper/three.md", "keep/x.md")
			require.NoError(t, s.MkdirAll(t.Context(), "d/sub/empty"))
			return s
		}

		t.Run("removes a file and keeps its parent", func(t *testing.T) {
			s := filled(t)
			require.NoError(t, s.Delete(t.Context(), "keep/x.md"))
			_, err := s.Stat(t.Context(), "keep/x.md")
			assert.ErrorIs(t, err, store.ErrNotFound)
			e, err := s.Stat(t.Context(), "keep")
			require.NoError(t, err, "the parent survives losing its last file")
			assert.True(t, e.Dir)
		})

		t.Run("removes a folder with everything below it", func(t *testing.T) {
			s := filled(t)
			require.NoError(t, s.Delete(t.Context(), "d/sub"))
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"d/", "d/one.md", "keep/", "keep/x.md"}, paths(l))
		})

		t.Run("missing is not an error", func(t *testing.T) {
			assert.NoError(t, newS(t).Delete(t.Context(), "missing/thing"))
		})

		t.Run("the root cannot be deleted", func(t *testing.T) {
			assert.ErrorIs(t, newS(t).Delete(t.Context(), ""), store.ErrBadPath)
		})
	})
}

func TestStore_copySource(t *testing.T) {
	t.Run("escapes every element of the key", func(t *testing.T) {
		assert.Equal(t, "b/r1/a%20b/c%2Bd.md", (&Store{bucket: "b"}).copySource("r1/a b/c+d.md"))
	})
	t.Run("escapes unicode", func(t *testing.T) {
		assert.Equal(t, "b/%C3%A4", (&Store{bucket: "b"}).copySource("ä"))
	})
}

func TestStore_copy(t *testing.T) {
	t.Run("copies the object", func(t *testing.T) {
		s := newStore(t, "r")
		write(t, s, "a b/c+d.md")
		require.NoError(t, s.copy(t.Context(), s.key("a b/c+d.md"), s.key("z.md")))
		got, err := s.Read(t.Context(), "z.md")
		require.NoError(t, err)
		assert.Equal(t, "content of a b/c+d.md", string(got))
	})
	t.Run("a missing source is an error", func(t *testing.T) {
		s := newStore(t, "r")
		assert.Error(t, s.copy(t.Context(), s.key("nope"), s.key("z.md")))
	})
}

func TestStore_Move(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("moves a file and creates the parents of the destination", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/x.md")
			require.NoError(t, s.Move(t.Context(), "a/x.md", "b/c/z.md"))
			got, err := s.Read(t.Context(), "b/c/z.md")
			require.NoError(t, err)
			assert.Equal(t, "content of a/x.md", string(got))
			_, err = s.Stat(t.Context(), "a/x.md")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})

		t.Run("an existing destination is an error", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/y.md", "b/c/z.md")
			assert.ErrorIs(t, s.Move(t.Context(), "a/y.md", "b/c/z.md"), store.ErrExists)
		})

		t.Run("a missing source is not found", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/y.md")
			assert.ErrorIs(t, s.Move(t.Context(), "a/nope.md", "q.md"), store.ErrNotFound)
		})

		t.Run("the emptied folder stays", func(t *testing.T) {
			s := newS(t)
			write(t, s, "a/y.md")
			require.NoError(t, s.Move(t.Context(), "a/y.md", "y.md"))
			e, err := s.Stat(t.Context(), "a")
			require.NoError(t, err)
			assert.True(t, e.Dir)
		})

		folders := func(t *testing.T) store.Store {
			s := newS(t)
			write(t, s, "skills/go/SKILL.md", "skills/go/ref/a.md", "skills/gopher.md", "other/x")
			require.NoError(t, s.MkdirAll(t.Context(), "skills/go/empty"))
			return s
		}

		t.Run("moves a folder with its contents", func(t *testing.T) {
			s := folders(t)
			require.NoError(t, s.Move(t.Context(), "skills/go", "archive/golang"))
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"archive/", "archive/golang/", "archive/golang/SKILL.md", "archive/golang/empty/",
				"archive/golang/ref/", "archive/golang/ref/a.md", "other/", "other/x", "skills/", "skills/gopher.md"}, paths(l),
				"a sibling sharing the name prefix is not moved")
			got, err := s.Read(t.Context(), "archive/golang/ref/a.md")
			require.NoError(t, err)
			assert.Equal(t, "content of skills/go/ref/a.md", string(got))
		})

		t.Run("a folder cannot move into itself", func(t *testing.T) {
			assert.ErrorIs(t, folders(t).Move(t.Context(), "skills", "skills/inner"), store.ErrBadPath)
		})

		t.Run("a folder onto an existing one is an error", func(t *testing.T) {
			assert.ErrorIs(t, folders(t).Move(t.Context(), "skills", "other"), store.ErrExists)
		})

		t.Run("the root cannot be moved", func(t *testing.T) {
			assert.ErrorIs(t, newS(t).Move(t.Context(), "", "x"), store.ErrBadPath)
		})
	})
}

func TestStore_MkdirAll(t *testing.T) {
	eachRoot(t, func(t *testing.T, newS func(*testing.T) *Store) {
		t.Run("creates the folder and its parents", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
			for _, p := range []string{"a", "a/b", "a/b/c"} {
				e, err := s.Stat(t.Context(), p)
				require.NoError(t, err, p)
				assert.True(t, e.Dir, p)
			}
		})

		t.Run("an existing folder is fine", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
			assert.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
		})

		t.Run("the root is fine", func(t *testing.T) {
			assert.NoError(t, newS(t).MkdirAll(t.Context(), ""))
		})

		t.Run("markers never show as files", func(t *testing.T) {
			s := newS(t)
			require.NoError(t, s.MkdirAll(t.Context(), "a/b/c"))
			l, err := s.List(t.Context(), "", true)
			require.NoError(t, err)
			assert.Equal(t, []string{"a/", "a/b/", "a/b/c/"}, paths(l))
		})

		t.Run("a file with the name is an error", func(t *testing.T) {
			s := newS(t)
			write(t, s, "f")
			assert.Error(t, s.MkdirAll(t.Context(), "f"))
		})

		t.Run("a bad path is rejected", func(t *testing.T) {
			assert.ErrorIs(t, newS(t).MkdirAll(t.Context(), "../x"), store.ErrBadPath)
		})
	})
}
