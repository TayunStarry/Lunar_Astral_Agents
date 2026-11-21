package config

import (
	"math/rand"
	"sync"
	"time"
)

var (
	rng   = rand.New(rand.NewSource(time.Now().UnixNano()))
	rngMu sync.Mutex
)

func SelectReplyStyle() string {
	p := AppConfig.Personality
	if len(p.ExtraStyles) == 0 {
		return p.DefaultStyle
	}
	rngMu.Lock()
	roll := rng.Float64()
	idx := rng.Intn(len(p.ExtraStyles))
	rngMu.Unlock()
	if roll > p.StyleProb {
		return p.DefaultStyle
	}
	return p.ExtraStyles[idx]
}
