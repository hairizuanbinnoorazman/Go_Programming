package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/datastore"
	"github.com/sirupsen/logrus"
	"google.golang.org/api/option"
	pb "google.golang.org/genproto/googleapis/datastore/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type testDatastore struct {
	pb.UnimplementedDatastoreServer
	commits     []*pb.CommitRequest
	commitError error
	entities    []*pb.EntityResult
}

func (s *testDatastore) BeginTransaction(context.Context, *pb.BeginTransactionRequest) (*pb.BeginTransactionResponse, error) {
	return &pb.BeginTransactionResponse{Transaction: []byte("test-transaction")}, nil
}

func (s *testDatastore) Commit(_ context.Context, req *pb.CommitRequest) (*pb.CommitResponse, error) {
	s.commits = append(s.commits, req)
	if s.commitError != nil {
		return nil, s.commitError
	}
	return &pb.CommitResponse{MutationResults: make([]*pb.MutationResult, len(req.Mutations))}, nil
}

func (s *testDatastore) Rollback(context.Context, *pb.RollbackRequest) (*pb.RollbackResponse, error) {
	return &pb.RollbackResponse{}, nil
}

func (s *testDatastore) RunQuery(context.Context, *pb.RunQueryRequest) (*pb.RunQueryResponse, error) {
	return &pb.RunQueryResponse{Batch: &pb.QueryResultBatch{
		EntityResults: s.entities, MoreResults: pb.QueryResultBatch_NO_MORE_RESULTS,
	}}, nil
}

func datastoreForTest(t *testing.T, server *testDatastore) *datastore.Client {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	rpc := grpc.NewServer()
	pb.RegisterDatastoreServer(rpc, server)
	go rpc.Serve(listener)
	t.Cleanup(rpc.Stop)
	conn, err := grpc.DialContext(context.Background(), "passthrough:///datastore-test",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	client, err := datastore.NewClient(context.Background(), "test-project", option.WithGRPCConn(conn))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestAddRejectsEmptyOrInvalidName(t *testing.T) {
	h := AddShoppingItem{Logger: logrus.New()}
	for _, body := range []string{`{}`, `{"name":""}`, `{"name":" \t\n "}`, `{"name":null}`, `{"name":12}`, `broken`} {
		t.Run(body, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", "/", strings.NewReader(body)))
			if w.Code != 400 {
				t.Fatalf("status = %d, want 400", w.Code)
			}
		})
	}
}

func TestAddReturnsSavedItem(t *testing.T) {
	server := &testDatastore{}
	client := datastoreForTest(t, server)
	w := httptest.NewRecorder()
	AddShoppingItem{Logger: logrus.New(), Datastore: *client, EntityTable: entityTable}.ServeHTTP(w,
		httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"  Milk  "}`)))
	if w.Code != 201 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("unexpected response: status %d, headers %v, body %s", w.Code, w.Header(), w.Body)
	}
	var item ShoppingItem
	if err := json.Unmarshal(w.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.ID == nil || item.ID.Kind != entityTable || item.ID.Name == "" || item.Name != "Milk" || item.Status != active || item.Created.IsZero() {
		t.Fatalf("unexpected saved item: %+v", item)
	}
	if len(server.commits) != 1 || len(server.commits[0].Mutations) != 1 {
		t.Fatalf("expected one saved item, got %v", server.commits)
	}
	saved := server.commits[0].Mutations[0].GetUpsert()
	if saved.GetKey().GetPath()[0].GetName() != item.ID.Name || saved.Properties["Name"].GetStringValue() != item.Name || saved.Properties["Status"].GetStringValue() != string(item.Status) || !saved.Properties["Created"].GetTimestampValue().AsTime().Equal(item.Created) {
		t.Fatalf("response does not match saved entity: %s", w.Body)
	}
}

func TestAddReportsFailedSave(t *testing.T) {
	server := &testDatastore{commitError: grpcstatus.Error(codes.PermissionDenied, "rejected")}
	client := datastoreForTest(t, server)
	w := httptest.NewRecorder()
	AddShoppingItem{Logger: logrus.New(), Datastore: *client, EntityTable: entityTable}.ServeHTTP(w,
		httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"Milk"}`)))
	if w.Code < 400 {
		t.Fatalf("failed save returned success: %d: %s", w.Code, w.Body)
	}
}

func TestBulkDeleteCommitsTogetherEvenAfterRefresh(t *testing.T) {
	server := &testDatastore{}
	client := datastoreForTest(t, server)
	first := datastore.NameKey(entityTable, "first", nil).Encode()
	second := datastore.NameKey(entityTable, "second", nil).Encode()
	raw, _ := json.Marshal(map[string]interface{}{"ids": []string{first, second, first}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Simulate the original page being closed or refreshed.
	req := httptest.NewRequest("DELETE", "/", strings.NewReader(string(raw))).WithContext(ctx)
	w := httptest.NewRecorder()
	DeleteShoppingItems{Logger: logrus.New(), Datastore: *client, EntityTable: entityTable}.ServeHTTP(w, req)
	if w.Code != 204 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	if len(server.commits) != 1 {
		t.Fatalf("got %d commits, want one", len(server.commits))
	}
	commit := server.commits[0]
	if commit.Mode != pb.CommitRequest_TRANSACTIONAL || string(commit.GetTransaction()) != "test-transaction" {
		t.Fatal("delete did not use a transaction")
	}
	if len(commit.Mutations) != 2 {
		t.Fatalf("got %d mutations, want two unique deletes", len(commit.Mutations))
	}
	for i, want := range []string{"first", "second"} {
		if got := commit.Mutations[i].GetDelete().GetPath()[0].GetName(); got != want {
			t.Fatalf("deleted %q, want %q", got, want)
		}
	}
}

func TestBulkDeleteReportsFailedCommit(t *testing.T) {
	server := &testDatastore{commitError: grpcstatus.Error(codes.PermissionDenied, "rejected")}
	client := datastoreForTest(t, server)
	raw, _ := json.Marshal(map[string]interface{}{"ids": []string{datastore.NameKey(entityTable, "first", nil).Encode()}})
	w := httptest.NewRecorder()
	DeleteShoppingItems{Logger: logrus.New(), Datastore: *client, EntityTable: entityTable}.ServeHTTP(w,
		httptest.NewRequest("DELETE", "/", strings.NewReader(string(raw))))
	if w.Code != 500 {
		t.Fatalf("status = %d, want failure", w.Code)
	}
}

func TestBulkDeleteValidatesAllKeysBeforeWriting(t *testing.T) {
	valid := datastore.NameKey(entityTable, "first", nil).Encode()
	foreign := datastore.NameKey("OtherKind", "other", nil).Encode()
	tooMany := make([]string, 501)
	for _, ids := range [][]string{nil, {}, {valid, "invalid"}, {valid, foreign}, tooMany} {
		raw, _ := json.Marshal(map[string]interface{}{"ids": ids})
		w := httptest.NewRecorder()
		// No client: an attempted write will fail the test.
		DeleteShoppingItems{Logger: logrus.New(), EntityTable: entityTable}.ServeHTTP(w,
			httptest.NewRequest("DELETE", "/", strings.NewReader(string(raw))))
		if w.Code != 400 {
			t.Fatalf("status = %d, want 400", w.Code)
		}
	}
}

func TestListOldestFirstWithStableTies(t *testing.T) {
	entity := func(name string, created time.Time) *pb.EntityResult {
		return &pb.EntityResult{Entity: &pb.Entity{
			Key: &pb.Key{Path: []*pb.Key_PathElement{{Kind: entityTable, IdType: &pb.Key_PathElement_Name{Name: name}}}},
			Properties: map[string]*pb.Value{
				"Name":    {ValueType: &pb.Value_StringValue{StringValue: name}},
				"Created": {ValueType: &pb.Value_TimestampValue{TimestampValue: timestamppb.New(created)}},
				"Status":  {ValueType: &pb.Value_StringValue{StringValue: "active"}},
			},
		}}
	}
	now := time.Now().UTC()
	server := &testDatastore{entities: []*pb.EntityResult{
		entity("newest", now), entity("b", now.Add(-time.Hour)), entity("a", now.Add(-time.Hour)),
	}}
	client := datastoreForTest(t, server)
	w := httptest.NewRecorder()
	ListShoppingItems{Logger: logrus.New(), Datastore: *client, EntityTable: entityTable}.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 {
		t.Fatalf("status = %d: %s", w.Code, w.Body)
	}
	var result struct {
		Items []ShoppingItem `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Items) != 3 || result.Items[0].Name != "a" || result.Items[1].Name != "b" || result.Items[2].Name != "newest" {
		t.Fatalf("unexpected order: %s", w.Body)
	}
}
