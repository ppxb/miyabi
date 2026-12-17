package subtitle

import "testing"

func TestTargetMatchesName(t *testing.T) {
	target := Target{Stem: "ABP-123"}
	valid := []string{
		"ABP-123.zh-CN.srt",
		"ABP-123.zh-TW.ass",
		"ABP-123.en.ssa",
		"ABP-123.ja.vtt",
		"ABP-123.uncensored.en.ass",
		"ABP-123.extended.zh-TW.ssa",
		"ABP-123.leaked.ja.vtt",
		"ABP-123.zh-CN.SRT",
	}
	for _, name := range valid {
		if !target.MatchesName(name) {
			t.Errorf("%q should match target %q", name, target.Stem)
		}
	}
	invalid := []string{
		"ABP-123.srt",
		"ABP-123.standard.zh-CN.srt",
		"ABP-123.uncensored.zh-CN.txt",
		"ABP-123.unsupported.zh-CN.srt",
		"ABP-123.zh-CN",
		"ABP-123.zh-CN.srt.bak",
		"ABP-1234.zh-CN.srt",
		"other.zh-CN.srt",
		".zh-CN.srt",
	}
	for _, name := range invalid {
		if target.MatchesName(name) {
			t.Errorf("%q should not match target %q", name, target.Stem)
		}
	}
	if (Target{}).MatchesName(".zh-CN.srt") {
		t.Error("empty stem must not match")
	}
}
