// Package cacheapi defines the private controller-to-cache protocol.
package cacheapi

import (
	"crypto/sha256"
	"encoding/hex"
	"time"
)

const Version = 1
const SourceHeader = "X-Runrs-Cache-Source"

var Sources = []string{"playwright", "npm", "apt", "pypi", "node", "flutter", "android", "maven", "gradle"}

type Object struct {
	Index                                                       bool
	UpstreamETag                                                string
	Expires                                                     time.Time
	ID, Path, Package, Version, Platform, SHA256, Origin, Check string
	Size, Hits                                                  int64
	LastUsed                                                    time.Time
	Pinned                                                      bool
}

type Limits struct {
	Enabled                              bool
	Budget, MaxFile                      int64
	Parallel, TimeoutSeconds, MaxAgeDays int
}

type Status struct {
	ScopedPurge                                bool
	Source                                     string
	Sources                                    []string
	API                                        int
	Build                                      string
	Limits                                     Limits
	Used, Free, Hits, Misses, Failed, External int64
	Active                                     int
	Problem                                    string
}

type List struct {
	Items []Object
	More  bool
}

type Request struct {
	AllSources        bool   `json:",omitempty"`
	Package           string `json:",omitempty"`
	Path, ID, Preview string
	Pin, IncludePins  bool
	Limits            Limits
}

type Result struct {
	RemovedPins                  []string `json:",omitempty"`
	ID, State, Preview, ObjectID string
	Total                        int64
	Count                        int
	Bytes                        int64
}

func Key(path string) string {
	return SourceKey("playwright", path)
}

func SourceKey(source, path string) string {
	id := sha256.Sum256([]byte(source + "/" + path))
	return hex.EncodeToString(id[:])
}
