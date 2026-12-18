package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ppxb/miyabi/internal/database"
	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

func TestPanAccountsReturnsEmptyArrayForEmptyStore(t *testing.T) {
	store, err := database.Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	manager, err := drive.New(t.Context(), store.Client, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	router := gin.New()
	router.GET("/accounts", panAccountsHandler(manager))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/accounts", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("accounts status = %d, want 200", response.Code)
	}
	assertPanJSON(t, response.Body.Bytes(), `[]`)
}

func TestPanFilesResponsePreservesJSONContract(t *testing.T) {
	for _, tc := range []struct {
		name string
		page pan.FilePage
		want string
	}{
		{name: "nil lists", want: `{"files":null,"path":null,"total":0,"page":1,"limit":100}`},
		{name: "empty lists", page: pan.FilePage{Files: []pan.File{}, Path: []pan.Directory{}},
			want: `{"files":[],"path":[],"total":0,"page":1,"limit":100}`},
		{name: "populated", page: pan.FilePage{
			Files: []pan.File{{ID: "10", ParentID: "1", Name: "movie.mp4", Size: 1024, PickCode: "pick", SHA1: "hash", GCID: "internal", UploadTime: 123},
				{ID: "11", ParentID: "1", Name: "Movies", IsDirectory: true}},
			Path: []pan.Directory{{ID: "0", Name: "root"}, {ID: "1", Name: "Media"}}, Total: 3,
			NextOffset: 2,
		}, want: `{"files":[{"id":"10","parent_id":"1","name":"movie.mp4","is_directory":false,"size":1024,"pick_code":"pick","sha1":"hash"},{"id":"11","parent_id":"1","name":"Movies","is_directory":true,"size":0,"pick_code":"","sha1":""}],"path":[{"id":"0","name":"root"},{"id":"1","name":"Media"}],"total":3,"page":1,"limit":100}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(filesResponse(tc.page, 1))
			if err != nil {
				t.Fatal(err)
			}
			assertPanJSON(t, body, tc.want)
		})
	}
}

func assertPanJSON(t *testing.T, body []byte, expected string) {
	t.Helper()
	var got, want any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("response = %s, want %s", body, expected)
	}
}

func TestPanAccountStatusPreservesJSONContract(t *testing.T) {
	body, err := json.Marshal(drive.AccountStatus{
		AccountID: "a", Provider: "115", Connected: true,
		Account: &pan.Account{
			ID: "42", Name: "Test", Avatar: "", Level: "basic",
			Space: pan.AccountSpace{
				Total:     pan.SpaceAmount{Bytes: 10, Formatted: "10 B"},
				Used:      pan.SpaceAmount{Bytes: 4, Formatted: "4 B"},
				Remaining: pan.SpaceAmount{Bytes: 6, Formatted: "6 B"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertPanJSON(t, body, `{
		"account_id":"a", "provider":"115", "connected":true,
		"account":{"id":"42", "name":"Test", "avatar":"", "level":"basic", "space":{
			"total":{"bytes":10,"formatted":"10 B"},
			"used":{"bytes":4,"formatted":"4 B"},
			"remaining":{"bytes":6,"formatted":"6 B"}
		}}
	}`)
}

func TestPanAccountStatusOmitsAbsentAccountAndDirectory(t *testing.T) {
	body, err := json.Marshal(drive.AccountStatus{})
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"connected":false}` {
		t.Fatalf("unexpected account status response: %s", body)
	}
}
