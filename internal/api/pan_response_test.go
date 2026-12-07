package api

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/ppxb/miyabi/internal/drive"
	"github.com/ppxb/miyabi/internal/pan"
)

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
			Files: []pan.File{{ID: "10", ParentID: "1", Name: "movie.mp4", Size: 1024, PickCode: "pick", SHA1: "hash"},
				{ID: "11", ParentID: "1", Name: "Movies", IsDirectory: true}},
			Path: []pan.Directory{{ID: "0", Name: "root"}, {ID: "1", Name: "Media"}}, Total: 3,
		}, want: `{"files":[{"id":"10","parent_id":"1","name":"movie.mp4","is_directory":false,"size":1024,"pick_code":"pick","sha1":"hash"},{"id":"11","parent_id":"1","name":"Movies","is_directory":true,"size":0,"pick_code":"","sha1":""}],"path":[{"id":"0","name":"root"},{"id":"1","name":"Media"}],"total":3,"page":1,"limit":100}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(filesResponse(tc.page, 1))
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("response = %s, want %s", body, tc.want)
			}
		})
	}
}

func TestPanAccountStatusOmitsAbsentAccountAndDirectory(t *testing.T) {
	body, err := json.Marshal(accountResponse(drive.AccountStatus{}))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != `{"connected":false}` {
		t.Fatalf("unexpected account status response: %s", body)
	}
}
