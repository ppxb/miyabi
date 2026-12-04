package javdb

import (
	"strings"
	"testing"

	"github.com/ppxb/miyabi/internal/domain"
	"golang.org/x/net/html"
)

func TestWebMagnets(t *testing.T) {
	document, err := html.Parse(strings.NewReader(`
<div class="magnet-links">
  <div class="item odd" data-size="5236" data-files="2" data-date="20261204">
    <div class="magnet-name">
      <a href="magnet:?xt=urn:btih:5E88C346525CDB57DD5DA8D58D9B725FF09C27AE&amp;dn=fixture">
        <span class="name">DSOD-131-LTX</span>
        <div class="tags"><span class="tag">高清</span><span class="tag">字幕</span></div>
      </a>
    </div>
  </div>
  <div class="item" data-size="1" data-files="1">
    <div class="magnet-name">
      <a href="magnet:?xt=urn:btih:0000000000000000000000000000000000000002"><span class="name">second</span></a>
    </div>
  </div>
</div>`))
	if err != nil {
		t.Fatal(err)
	}

	magnets := webMagnets(document)
	if len(magnets) != 2 {
		t.Fatalf("len=%d %+v", len(magnets), magnets)
	}
	first := magnets[0]
	if first.Hash != "5e88c346525cdb57dd5da8d58d9b725ff09c27ae" || first.Name != "DSOD-131-LTX" ||
		first.Size != int64(5236)<<20 || first.FilesCount != 2 || first.CreatedAt != "2026-12-04" ||
		!first.HasSubtitle || !first.HD || len(first.Tags) != 2 ||
		len(first.Sources) != 1 || first.Sources[0] != domain.MagnetSourceJavDB {
		t.Fatalf("first=%+v", first)
	}
	if magnets[1].Hash != "0000000000000000000000000000000000000002" || magnets[1].Size != 1<<20 {
		t.Fatalf("second=%+v", magnets[1])
	}
}
