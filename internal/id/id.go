// Package id makes opaque, unguessable identifiers.
package id

import (
	"crypto/rand"
	"encoding/base32"
	"strings"
)

var encoding = base32.NewEncoding("abcdefghijkmnpqrstuvwxyz23456789").WithPadding(base32.NoPadding)

// New returns prefix_ followed by 16 characters carrying 80 random bits.
func New(prefix string) string {
	var raw [10]byte
	rand.Read(raw[:])
	return prefix + "_" + encoding.EncodeToString(raw[:])
}

// Secret returns 160 random bits for use as a bearer token.
func Secret() string {
	var raw [20]byte
	rand.Read(raw[:])
	return strings.ToLower(encoding.EncodeToString(raw[:]))
}
