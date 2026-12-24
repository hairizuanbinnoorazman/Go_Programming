package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/firestore"
	"golang.org/x/oauth2"
	"google.golang.org/api/iterator"
	"google.golang.org/api/option"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Row map[string]any

func str(r Row, k string) string { s, _ := r[k].(string); return s }
func now() string                { return time.Now().UTC().Format(time.RFC3339) }
func id(s string) string         { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
func clone(r Row) Row {
	c := Row{}
	for k, v := range r {
		c[k] = v
	}
	return c
}

type Store interface {
	Get(context.Context, string, string) (Row, error)
	List(context.Context, string) ([]Row, error)
	Put(context.Context, string, string, Row, bool) error
	Close() error
}

var errMissing = errors.New("record not found")

type FireStore struct {
	client *firestore.Client
	prefix string
}

func newStore(ctx context.Context) (*FireStore, error) {
	project := os.Getenv("GOOGLE_CLOUD_PROJECT")
	if project == "" {
		return nil, errors.New("GOOGLE_CLOUD_PROJECT is required")
	}
	database := os.Getenv("FIRESTORE_DATABASE")
	if database == "" {
		database = "(default)"
	}
	options := []option.ClientOption{}
	// Optional short-lived administrator token for local imports. Production uses
	// its existing workload identity; no refresh token or key file is required.
	if token := os.Getenv("FOOD_ADMIN_ACCESS_TOKEN"); token != "" {
		options = append(options, option.WithTokenSource(oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})))
	}
	c, e := firestore.NewClientWithDatabase(ctx, project, database, options...)
	if e != nil {
		return nil, e
	}
	return &FireStore{c, "food_"}, nil
}
func (s *FireStore) doc(table, key string) *firestore.DocumentRef {
	return s.client.Collection(s.prefix + table).Doc(id(key))
}
func (s *FireStore) Get(ctx context.Context, table, key string) (Row, error) {
	snap, e := s.doc(table, key).Get(ctx)
	if status.Code(e) == codes.NotFound {
		return nil, errMissing
	}
	if e != nil {
		return nil, e
	}
	var r Row
	e = json.Unmarshal([]byte(snap.Data()["json"].(string)), &r)
	return r, e
}
func (s *FireStore) List(ctx context.Context, table string) ([]Row, error) {
	result := []Row{}
	it := s.client.Collection(s.prefix + table).Documents(ctx)
	defer it.Stop()
	for {
		snap, e := it.Next()
		if e == iterator.Done {
			break
		}
		if e != nil {
			return nil, e
		}
		var r Row
		if e = json.Unmarshal([]byte(snap.Data()["json"].(string)), &r); e != nil {
			return nil, e
		}
		result = append(result, r)
	}
	// Serialize once per record, rather than allocating large menu encodings on
	// every comparison while background jobs build their snapshot.
	type orderedRow struct {
		row Row
		key string
	}
	ordered := make([]orderedRow, len(result))
	for i, row := range result {
		b, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		ordered[i] = orderedRow{row, string(b)}
	}
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].key < ordered[j].key })
	for i, row := range ordered {
		result[i] = row.row
	}
	return result, nil
}
func (s *FireStore) Put(ctx context.Context, table, key string, r Row, insertOnly bool) error {
	ref := s.doc(table, key)
	return s.client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, e := tx.Get(ref)
		if e != nil && status.Code(e) != codes.NotFound {
			return e
		}
		v := clone(r)
		if e == nil {
			if insertOnly {
				return nil
			}
			var old Row
			if e = json.Unmarshal([]byte(snap.Data()["json"].(string)), &old); e != nil {
				return e
			}
			if table == "leads" || table == "outlets" {
				if table == "outlets" {
					retainOutletReview(v, old)
				}
				for _, k := range []string{"first_seen", "city", "source"} {
					v[k] = old[k]
				}
				for _, k := range []string{"source_kind", "establishment_type", "scheme"} {
					if v[k] == nil {
						v[k] = old[k]
					}
				}
			}
			if table == "health" && str(v, "success") == "" {
				v["success"] = old["success"]
			}
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		return tx.Set(ref, map[string]any{"json": string(b)})
	})
}
func (s *FireStore) Close() error { return s.client.Close() }

// Bulk catalogue refreshes run under the existing ingestion lease. Preserve the
// first observation while avoiding thousands of serial read/write transactions.
func (s *FireStore) PutRows(ctx context.Context, table string, rows map[string]Row) error {
	previous := map[string]Row{}
	if table == "outlets" {
		old, e := s.List(ctx, table)
		if e != nil {
			return e
		}
		for _, r := range old {
			previous[str(r, "key")] = r
		}
	}
	bw := s.client.BulkWriter(ctx)
	defer bw.End()
	jobs := []*firestore.BulkWriterJob{}
	for key, r := range rows {
		v := clone(r)
		if prior := previous[key]; prior != nil && table == "outlets" {
			v["first_seen"] = prior["first_seen"]
			retainOutletReview(v, prior)
		}
		b, e := json.Marshal(v)
		if e != nil {
			return e
		}
		job, e := bw.Set(s.doc(table, key), map[string]any{"json": string(b)})
		if e != nil {
			return e
		}
		jobs = append(jobs, job)
	}
	bw.Flush()
	for _, job := range jobs {
		if _, e := job.Results(); e != nil {
			return e
		}
	}
	return nil
}

// Cache bodies are immutable, content-addressed chunks below Firestore's 1 MiB limit.
const chunkSize = 384 * 1024

func saveCache(ctx context.Context, s Store, url string, body []byte, etag, modified, stamp string) error {
	chunks := []string{}
	for start := 0; start < len(body); start += chunkSize {
		end := min(start+chunkSize, len(body))
		b := body[start:end]
		key := id(string(b))
		chunks = append(chunks, key)
		if e := s.Put(ctx, "cache_chunks", key, Row{"body": base64.StdEncoding.EncodeToString(b)}, true); e != nil {
			return e
		}
	}
	return s.Put(ctx, "cache", url, Row{"url": url, "chunks": strings.Join(chunks, ","), "etag": etag, "modified": modified, "fetched": stamp}, false)
}
func cacheBody(ctx context.Context, s Store, r Row) ([]byte, error) {
	b := []byte{}
	if str(r, "chunks") == "" {
		return b, nil
	}
	for _, key := range strings.Split(str(r, "chunks"), ",") {
		c, e := s.Get(ctx, "cache_chunks", key)
		if e != nil {
			return nil, e
		}
		v, e := base64.StdEncoding.DecodeString(str(c, "body"))
		if e != nil {
			return nil, e
		}
		b = append(b, v...)
	}
	return b, nil
}
func importSeed(ctx context.Context, s Store, path string) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	var data map[string][]Row
	if e = json.Unmarshal(b, &data); e != nil {
		return e
	}
	for _, table := range []string{"leads", "outlets", "evidence", "health", "cache"} {
		for _, r := range data[table] {
			key := str(r, map[string]string{"leads": "url", "outlets": "key", "evidence": "id", "health": "source", "cache": "url"}[table])
			if key == "" {
				return fmt.Errorf("missing key for %s", table)
			}
			if table == "cache" {
				if _, e = s.Get(ctx, table, key); e == nil {
					continue
				} else if !errors.Is(e, errMissing) {
					return e
				}
				body, e := base64.StdEncoding.DecodeString(str(r, "body"))
				if e != nil {
					return e
				}
				e = saveCache(ctx, s, key, body, str(r, "etag"), str(r, "modified"), str(r, "fetched"))
				if e != nil {
					return e
				}
			} else if e = s.Put(ctx, table, key, r, true); e != nil {
				return e
			}
		}
	}
	return nil
}

// A bounded lease prevents overlapping import/refresh jobs from racing observation dates.
// Mutating commands have at most a fourteen-minute deadline, shorter than this lease.
func (s *FireStore) acquireLease(ctx context.Context) (func(), error) {
	ref := s.client.Collection(s.prefix + "locks").Doc("ingestion")
	owner := id(fmt.Sprintf("%d", time.Now().UnixNano()))
	e := s.client.RunTransaction(ctx, func(ctx context.Context, tx *firestore.Transaction) error {
		snap, e := tx.Get(ref)
		if e != nil && status.Code(e) != codes.NotFound {
			return e
		}
		if e == nil {
			until, _ := snap.Data()["until"].(time.Time)
			if time.Now().Before(until) {
				return errors.New("another ingestion job is running; retry later")
			}
		}
		return tx.Set(ref, map[string]any{"owner": owner, "until": time.Now().Add(15 * time.Minute)})
	})
	if e != nil {
		return nil, e
	}
	return func() {
		c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = s.client.RunTransaction(c, func(ctx context.Context, tx *firestore.Transaction) error {
			snap, e := tx.Get(ref)
			if e != nil {
				return e
			}
			if snap.Data()["owner"] != owner {
				return nil
			}
			return tx.Delete(ref)
		})
	}, nil
}
