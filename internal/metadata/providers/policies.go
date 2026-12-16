package providers

import (
	"time"

	"github.com/ppxb/miyabi/internal/metadata"
)

// A studio can confirm its own codes independently of scheduling priority.
func officialPolicy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	p.Official = true
	return p
}

func (*FANZA) Policy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	p.Order, p.Supplemental = -3, false
	return p
}

func (*Avwho) Policy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	p.Order, p.Timeout = -2, 12*time.Second
	return p
}

func (*JavDB) Policy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	p.Order, p.Timeout, p.Supplemental, p.PlotFallback = -1, 8*time.Second, false, true
	return p
}

func (*Avmoo) Policy() metadata.SourcePolicy {
	p := metadata.DefaultSourcePolicy()
	p.Timeout = 12 * time.Second
	return p
}

func (*Caribbeancom) Policy() metadata.SourcePolicy        { return officialPolicy() }
func (*CaribbeancomPremium) Policy() metadata.SourcePolicy { return officialPolicy() }
func (*CodeAV) Policy() metadata.SourcePolicy              { return metadata.DefaultSourcePolicy() }
func (*Dahlia) Policy() metadata.SourcePolicy              { return officialPolicy() }
func (*Duga) Policy() metadata.SourcePolicy                { return metadata.DefaultSourcePolicy() }
func (*FC2) Policy() metadata.SourcePolicy                 { return officialPolicy() }
func (*FC2DB) Policy() metadata.SourcePolicy               { return metadata.DefaultSourcePolicy() }
func (*h0930Source) Policy() metadata.SourcePolicy         { return officialPolicy() }
func (*Heydouga) Policy() metadata.SourcePolicy            { return officialPolicy() }
func (*HEYZO) Policy() metadata.SourcePolicy               { return officialPolicy() }
func (*Jav321) Policy() metadata.SourcePolicy              { return metadata.DefaultSourcePolicy() }
func (*JavBooks) Policy() metadata.SourcePolicy            { return metadata.DefaultSourcePolicy() }
func (*JavBus) Policy() metadata.SourcePolicy              { return metadata.DefaultSourcePolicy() }
func (*MuraMura) Policy() metadata.SourcePolicy            { return officialPolicy() }
func (*OnePondo) Policy() metadata.SourcePolicy            { return officialPolicy() }
func (*Pacopacomama) Policy() metadata.SourcePolicy        { return officialPolicy() }
func (*R18) Policy() metadata.SourcePolicy                 { return metadata.DefaultSourcePolicy() }
func (*TenMusume) Policy() metadata.SourcePolicy           { return officialPolicy() }
func (*TokyoHot) Policy() metadata.SourcePolicy            { return officialPolicy() }
