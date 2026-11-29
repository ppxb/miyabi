package nfo

import (
	"encoding/xml"
	"net/url"
	"strings"
	"testing"
)

func TestActorAvatarSourceRoundTripsWithoutAnEmbyDownloadURL(t *testing.T) {
	for _, input := range []string{
		`<movie><num>ABP-001</num><actor miyabi_provider="javdb"><miyabi_sourceid>actor-1</miyabi_sourceid><sourceid>miyabi-actor-7</sourceid><name>Actor</name><thumb>https://cdn.example/encoded.jpg</thumb></actor></movie>`,
		`<movie><num>ABP-001</num><actor miyabi_provider="javdb"><miyabi_sourceid>actor-1</miyabi_sourceid><sourceid>miyabi-actor-7</sourceid><name>Actor</name><miyabi_avatar>https://cdn.example/encoded.jpg</miyabi_avatar></actor></movie>`,
	} {
		doc, err := Decode([]byte(input))
		if err != nil {
			t.Fatal(err)
		}
		if len(doc.Actors) != 1 || doc.Actors[0].Thumb != "https://cdn.example/encoded.jpg" {
			t.Fatalf("avatar source lost: %+v", doc.Actors)
		}
		body, err := Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		var exported struct {
			Actors []struct {
				Thumb string `xml:"thumb"`
			} `xml:"actor"`
		}
		if err := xml.Unmarshal(body, &exported); err != nil {
			t.Fatal(err)
		}
		if exported.Actors[0].Thumb != "" || !strings.Contains(string(body), "<miyabi_avatar>") {
			t.Fatalf("export exposes encoded image to Emby: %s", body)
		}
		restored, err := Decode(body)
		if err != nil || restored.Actors[0].Thumb != doc.Actors[0].Thumb || restored.Actors[0].ID != "actor-1" {
			t.Fatalf("rescan lost avatar metadata: %+v, %v", restored.Actors, err)
		}
	}
}

func TestActorWritesStableSourceIDAndKeepsMiyabiIdentity(t *testing.T) {
	doc := Movie{Code: "ABP-001", Actors: []Actor{
		{Provider: "fanza", ID: "1061586", Name: "森日向子", MediaServerID: "miyabi-actor-107"},
	}}
	body, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `miyabi_provider="fanza"`) ||
		!strings.Contains(text, "<miyabi_sourceid>1061586</miyabi_sourceid>") ||
		!strings.Contains(text, "<sourceid>miyabi-actor-107</sourceid>") {
		t.Fatalf("unexpected actor identity: %s", body)
	}
	restored, err := Decode(body)
	if err != nil || restored.Actors[0].Provider != "fanza" || restored.Actors[0].ID != "1061586" ||
		restored.Actors[0].MediaServerID != "miyabi-actor-107" {
		t.Fatalf("actor identity lost: %+v, %v", restored.Actors, err)
	}
}

func TestUnfamiliarNumbersRoundTripWithSafeFilenames(t *testing.T) {
	seen := make(map[string]bool)
	for _, code := range []string{"GLOD-0436", "KNB-M014", "Studio.26.09.05", "作品/限定 #007", "A/B", "A%2FB", "A+B", "A B", `A\B:001`} {
		stem := FileStem(code)
		if strings.ContainsAny(stem, `/\:*?"<>|`) || seen[stem] {
			t.Fatalf("unsafe or colliding filename for %q: %q", code, stem)
		}
		seen[stem] = true
		if decoded, err := url.QueryUnescape(stem); err != nil || decoded != code {
			t.Fatalf("filename lost catalogue identity: %q -> %q", code, stem)
		}
		doc := Movie{Code: code, Title: "Fixture", Thumbs: []Thumb{{Aspect: "poster", Path: stem + "-poster.jpg"}}}
		body, err := Encode(doc)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := Decode(body)
		if err != nil || restored.Code != code || restored.Poster() != doc.Poster() {
			t.Fatalf("number or artwork reference changed during NFO round trip: %#v, %v", restored, err)
		}
	}
	if FileStem("KNB-M014") != "KNB-M014" {
		t.Fatal("changed a conventional sidecar filename")
	}
}

func TestRoundTripPreservesSourceIDs(t *testing.T) {
	input := []byte(`<movie>
  <title>Fixture &amp; title</title><num>ABP-001</num>
  <uniqueid type="javdb" default="true">fixture-movie</uniqueid>
  <premiered>2024-01-02</premiered><runtime>120</runtime><rating>4.5</rating>
  <director provider="javdb" sourceid="director-1">Director</director>
  <studio provider="javdb" sourceid="maker-1">Maker</studio><set provider="javdb" sourceid="series-1"><name>Series</name></set>
  <actor miyabi_provider="javdb"><miyabi_sourceid>actor-1</miyabi_sourceid><name>Actor</name><sourceid>miyabi-actor-7</sourceid><name_zht>演員</name_zht><gender>female</gender></actor>
  <tag provider="javdb" sourceid="tag-1" category="category-1" name_zht="標籤">Tag</tag>
  <thumb aspect="poster">ABP-001-poster.jpg</thumb><fanart><thumb>ABP-001-fanart.jpg</thumb></fanart>
  <plot>Source synopsis</plot>
</movie>`)
	doc, err := Decode(input)
	if err != nil {
		t.Fatal(err)
	}
	body, err := Encode(doc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<plot>Source synopsis</plot>") {
		t.Fatal("NFO dropped plot")
	}
	got, err := Decode(body)
	if err != nil {
		t.Fatal(err)
	}
	if got.Code != "ABP-001" || got.Title != "Fixture & title" ||
		got.Director.ID != "director-1" || got.Studio.ID != "maker-1" || got.Set.ID != "series-1" ||
		got.Runtime != 120 || got.Premiered != "2024-01-02" || got.Rating != 4.5 {
		t.Fatalf("movie metadata changed: %#v", got)
	}
	// The fixture keeps a legacy actor <name_zht>; it must be ignored.
	if len(got.Actors) != 1 || got.Actors[0].ID != "actor-1" || got.Actors[0].Gender != "female" ||
		got.Actors[0].MediaServerID != "miyabi-actor-7" {
		t.Fatalf("actor metadata changed: %#v", got.Actors)
	}
	if len(got.Tags) != 1 || got.Tags[0].ID != "tag-1" || got.Tags[0].CategoryID != "category-1" ||
		got.Tags[0].NameZHT != "標籤" {
		t.Fatalf("tag metadata changed: %#v", got.Tags)
	}
	if got.Poster() != "ABP-001-poster.jpg" || got.Fanart != "ABP-001-fanart.jpg" {
		t.Fatalf("relative artwork references changed: %#v", got)
	}
}
