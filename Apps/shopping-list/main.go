package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"cloud.google.com/go/datastore"
	stackdriver "github.com/TV4/logrus-stackdriver-formatter"
	"github.com/gofrs/uuid"
	"github.com/gorilla/mux"
	"github.com/gorilla/securecookie"
	"github.com/sirupsen/logrus"
)

var (
	serviceName = "shopping-list"
	version     = "1.0.0"
	entityTable = "ShoppingItems"
)

type Auth struct {
	HashKey    []byte
	BlockKey   []byte
	CookieName string
}

func main() {
	logger := logrus.New()
	logger.Formatter = stackdriver.NewFormatter(
		stackdriver.WithService(serviceName),
		stackdriver.WithVersion(version),
	)
	logger.Level = logrus.InfoLevel
	logger.Info("Server start")

	adminUser := os.Getenv("ADMIN_USER")
	if adminUser == "" {
		log.Println("no admin user set")
		os.Exit(1)
	}

	adminPassword := os.Getenv("ADMIN_PASS")
	if adminPassword == "" {
		log.Println("no admin pass set")
		os.Exit(1)
	}

	hashKey := os.Getenv("HASH_KEY")
	if hashKey == "" {
		log.Println("no hash key set")
		os.Exit(1)
	}

	blockKey := os.Getenv("BLOCK_KEY")
	if blockKey == "" {
		log.Println("no block key set")
		os.Exit(1)
	}

	cookieName := os.Getenv("COOKIE_NAME")
	if cookieName == "" {
		log.Println("no cookie name set")
		os.Exit(1)
	}

	// projectID := os.Getenv("DATASTORE_PROJECT_ID")
	// if cookieName == "" {
	// 	log.Println("no project id set")
	// 	os.Exit(1)
	// }

	dsClient, err := datastore.NewClient(context.TODO(), "")
	if err != nil {
		logger.Fatalf("unable to connect to datastore")
		panic("failed")
	}

	r := mux.NewRouter()
	r.NotFoundHandler = NotFound{
		Logger: logger,
	}
	r.Handle("/login", Login{Logger: logger, AdminUser: adminUser, AdminPass: adminPassword})
	r.Handle("/api/shopping-list/v1/item", AddShoppingItem{
		Logger:      logger,
		Datastore:   *dsClient,
		EntityTable: entityTable,
	}).Methods("POST")
	r.Handle("/api/shopping-list/v1/item", ListShoppingItems{
		Logger:      logger,
		Datastore:   *dsClient,
		EntityTable: entityTable,
	}).Methods("GET")
	r.Handle("/api/shopping-list/v1/item", DeleteShoppingItems{
		Logger: logger, Datastore: *dsClient, EntityTable: entityTable,
	}).Methods("DELETE")
	r.Handle("/api/shopping-list/v1/item/{id}", ModifyShoppingItem{
		Logger:      logger,
		Datastore:   *dsClient,
		EntityTable: entityTable,
	}).Methods("PATCH")
	r.Handle("/api/shopping-list/v1/item/{id}", DeleteShoppingItem{
		Logger:      logger,
		Datastore:   *dsClient,
		EntityTable: entityTable,
	}).Methods("DELETE")

	addFrontendRoutes(r)

	srv := http.Server{
		Handler: r,
		Addr:    fmt.Sprintf("%v:%v", "0.0.0.0", "8080"),
	}

	logger.Fatal(srv.ListenAndServe())
}

type Logger interface {
	Debug(args ...interface{})
	Debugf(format string, args ...interface{})
	Info(args ...interface{})
	Infof(format string, args ...interface{})
	Warning(args ...interface{})
	Warningf(format string, args ...interface{})
	Error(args ...interface{})
	Errorf(format string, args ...interface{})
}

type Login struct {
	Logger    Logger
	AdminUser string
	AdminPass string
	Auth      Auth
}

func (h Login) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start Login handler")
	defer h.Logger.Infof("end Login handler")

	type loginInput struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}

	raw, err := ioutil.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("died"))
		return
	}
	var l loginInput
	json.Unmarshal(raw, &l)
	if l.Username != h.AdminUser || l.Password != h.AdminPass {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("bad username or password"))
		return
	}

	value := map[string]string{
		"username": h.AdminUser,
	}

	s := securecookie.New(h.Auth.HashKey, h.Auth.BlockKey)
	encoded, err := s.Encode(h.Auth.CookieName, value)
	if err != nil {
		errMsg := fmt.Sprintf("Error - unable to set authorization token. Error: %v", err)
		h.Logger.Error(errMsg)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(errMsg))
		return
	}
	cookie := &http.Cookie{
		Name:     h.Auth.CookieName,
		Value:    encoded,
		Path:     "/",
		Secure:   false,
		HttpOnly: true,
		SameSite: http.SameSiteDefaultMode,
	}
	http.SetCookie(w, cookie)

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("ok"))
}

type AuthDecorator struct {
	Logger      Logger
	Auth        Auth
	AdminUser   string
	NextHandler http.Handler
}

func (h AuthDecorator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start AuthDecorator handler")
	defer h.Logger.Infof("end AuthDecorator handler")

	ctx := r.Context()
	s := securecookie.New(h.Auth.HashKey, h.Auth.BlockKey)
	cookie, cookieErr := r.Cookie(h.Auth.CookieName)
	value := make(map[string]string)
	if cookieErr == nil {
		err := s.Decode(h.Auth.CookieName, cookie.Value, &value)
		if err != nil {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte("unauthorized"))
			h.Logger.Errorf("unable to decode cookie : %v", err)
			return
		}
	} else {
		h.Logger.Error(cookieErr)
	}

	if value["username"] != h.AdminUser {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte("unauthorized"))
		h.Logger.Errorf("username is not the same")
		return
	}

	h.NextHandler.ServeHTTP(w, r.WithContext(ctx))
}

type status string

var (
	active status = "active"
	incart status = "in-cart"
)

type ShoppingItem struct {
	ID      *datastore.Key `datastore:"__key__" json:"ID"`
	Name    string         `json:"name"`
	Created time.Time      `json:"created"`
	Status  status         `json:"status"`
}

type AddShoppingItem struct {
	Logger      Logger
	Datastore   datastore.Client
	EntityTable string
}

func (h AddShoppingItem) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start AddShoppingItem handler")
	defer h.Logger.Infof("end AddShoppingItem handler")
	ctx := r.Context()

	type addShoppingListReq struct {
		Name string `json:"name"`
	}

	raw, err := ioutil.ReadAll(r.Body)
	if err != nil {
		h.Logger.Errorf("unable to read request body :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad request"))
		return
	}
	var req addShoppingListReq
	if err := json.Unmarshal(raw, &req); err != nil {
		http.Error(w, "invalid item", http.StatusBadRequest)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		http.Error(w, "item name is required", http.StatusBadRequest)
		return
	}

	uid, _ := uuid.NewV4()

	key := datastore.NameKey(h.EntityTable, uid.String(), nil)
	e := ShoppingItem{Name: req.Name, Created: time.Now(), Status: active}
	_, err = h.Datastore.Put(ctx, key, &e)

	if err != nil {
		h.Logger.Errorf("unable to save data into datastore :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad request"))
		return
	}

	e.ID = key
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(e)
}

type ModifyShoppingItem struct {
	Logger      Logger
	Datastore   datastore.Client
	EntityTable string
}

func (h ModifyShoppingItem) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start ModifyShoppingItem handler")
	defer h.Logger.Infof("end ModifyShoppingItem handler")

	ctx := r.Context()

	params := mux.Vars(r)
	id := params["id"]

	k, err := datastore.DecodeKey(id)
	if err != nil {
		h.Logger.Errorf("unable to decode key :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("unable to decode id key"))
		return
	}

	var item ShoppingItem
	err = h.Datastore.Get(ctx, k, &item)
	if err != nil {
		h.Logger.Errorf("unable to get key from datastore :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("unable to get item from datastore"))
		return
	}

	type updateShoppingItemReq struct {
		Status status `json:"status"`
	}

	raw, err := ioutil.ReadAll(r.Body)
	if err != nil {
		h.Logger.Errorf("unable to get json body from http body :: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("unable to get json body from http body"))
		return
	}

	var ur updateShoppingItemReq
	json.Unmarshal(raw, &ur)

	item.Status = ur.Status
	_, err = h.Datastore.Put(ctx, k, &item)
	if err != nil {
		h.Logger.Errorf("unable to update item :: %v", err)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte("unable to update item"))
		return
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("update ok"))
}

type DeleteShoppingItem struct {
	Logger      Logger
	Datastore   datastore.Client
	EntityTable string
}

func (h DeleteShoppingItem) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start DeleteShoppingItem handler")
	defer h.Logger.Infof("end DeleteShoppingItem handler")

	ctx := r.Context()

	params := mux.Vars(r)
	id := params["id"]

	k, err := datastore.DecodeKey(id)
	if err != nil {
		h.Logger.Errorf("unable to decode key :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("unable to decode id key"))
		return
	}

	err = h.Datastore.Delete(ctx, k)
	if err != nil {
		h.Logger.Errorf("unable to delete key :: %v", k.Name)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("unable to delete key"))
		return
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("delete ok"))
}

// DeleteShoppingItems removes the supplied items in one atomic commit.
type DeleteShoppingItems struct {
	Logger      Logger
	Datastore   datastore.Client
	EntityTable string
}

func (h DeleteShoppingItems) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	raw, err := ioutil.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || json.Unmarshal(raw, &req) != nil || len(req.IDs) == 0 || len(req.IDs) > 500 {
		http.Error(w, "provide between 1 and 500 item IDs", http.StatusBadRequest)
		return
	}
	keys := make([]*datastore.Key, 0, len(req.IDs))
	seen := make(map[string]bool)
	for _, id := range req.IDs {
		key, err := datastore.DecodeKey(id)
		if err != nil || key.Kind != h.EntityTable || key.Parent != nil || key.Namespace != "" || key.Incomplete() {
			http.Error(w, "invalid item ID", http.StatusBadRequest)
			return
		}
		if !seen[id] {
			keys = append(keys, key)
			seen[id] = true
		}
	}
	// Once accepted, a refresh must not interrupt the commit. Bound its lifetime.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 30*time.Second)
	defer cancel()
	_, err = h.Datastore.RunInTransaction(ctx, func(tx *datastore.Transaction) error {
		return tx.DeleteMulti(keys)
	})
	if err != nil {
		h.Logger.Errorf("unable to delete items :: %v", err)
		http.Error(w, "unable to delete items; please retry", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type ListShoppingItems struct {
	Logger      Logger
	Datastore   datastore.Client
	EntityTable string
}

func (h ListShoppingItems) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Logger.Infof("start ListShoppingItems handler")
	defer h.Logger.Infof("end ListShoppingItems handler")

	ctx := r.Context()

	var items []ShoppingItem
	q := datastore.NewQuery(h.EntityTable)
	_, err := h.Datastore.GetAll(ctx, q, &items)

	if err != nil {
		h.Logger.Errorf("unable to get all records from datastore :: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("bad request"))
		return
	}

	if items == nil {
		items = []ShoppingItem{}
	}

	// Sort in memory so legacy records without an indexed Created property remain visible.
	sort.Slice(items, func(i, j int) bool {
		if items[i].Created.Equal(items[j].Created) {
			return items[i].ID.Encode() < items[j].ID.Encode()
		}
		return items[i].Created.Before(items[j].Created)
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	resp := map[string]interface{}{}
	resp["items"] = items
	respRaw, _ := json.Marshal(resp)

	w.WriteHeader(http.StatusOK)
	w.Write(respRaw)
}
