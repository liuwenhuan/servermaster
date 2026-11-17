package core

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// ChunkedSecrets lets a keychain with a size limit hold values larger than the limit. The Windows Credential Manager
// takes at most 2560 bytes per entry, which an RSA-4096 private key (about 3.3 KB) already exceeds. A value longer than
// Max is stored as parts: the entry of the key holds a header "\x00vpsm-chunks:<n>" and the parts are the entries
// "<key>#part1" … "<key>#part<n>". Shorter values are stored as they are, so nothing changes for them. Get understands
// both forms whatever Max is, Max <= 0 turns the splitting off.
type ChunkedSecrets struct {
	Inner Secrets
	Max   int // largest value written in one piece (bytes)
}

const chunkMagic = "\x00vpsm-chunks:"

func chunkKey(k string, i int) string { return k + "#part" + strconv.Itoa(i) }

// chunkCount reads the header; ok is false for an ordinary value.
func chunkCount(v []byte) (int, bool) {
	rest, found := bytes.CutPrefix(v, []byte(chunkMagic))
	if !found {
		return 0, false
	}
	n, err := strconv.Atoi(string(rest))
	if err != nil || n < 1 || n > 4096 {
		return 0, false
	}
	return n, true
}

func (c ChunkedSecrets) Get(k string) ([]byte, error) {
	v, err := c.Inner.Get(k)
	if err != nil {
		return nil, err
	}
	n, ok := chunkCount(v)
	if !ok {
		return v, nil
	}
	var out []byte
	for i := 1; i <= n; i++ {
		p, err := c.Inner.Get(chunkKey(k, i))
		if err != nil {
			if errors.Is(err, ErrNoSecret) {
				return nil, fmt.Errorf("keychain: part %d of %d of %q is missing", i, n, k)
			}
			return nil, err
		}
		out = append(out, p...)
	}
	return out, nil
}

func (c ChunkedSecrets) Set(k string, v []byte) error {
	old, oerr := c.Inner.Get(k)
	oldN := 0
	if oerr == nil {
		oldN, _ = chunkCount(old)
	}
	if c.Max <= 0 || len(v) <= c.Max {
		if err := c.Inner.Set(k, v); err != nil {
			return err
		}
		c.dropParts(k, 1, oldN)
		return nil
	}
	n := (len(v) + c.Max - 1) / c.Max
	for i := 1; i <= n; i++ {
		end := min(i*c.Max, len(v))
		if err := c.Inner.Set(chunkKey(k, i), v[(i-1)*c.Max:end]); err != nil {
			c.dropParts(k, 1, i-1)
			return err
		}
	}
	// the header goes last: a reader never sees a header whose parts are not all there
	if err := c.Inner.Set(k, []byte(chunkMagic+strconv.Itoa(n))); err != nil {
		c.dropParts(k, 1, n)
		return err
	}
	c.dropParts(k, n+1, oldN)
	return nil
}

func (c ChunkedSecrets) Delete(k string) error {
	old, err := c.Inner.Get(k)
	if err == nil {
		if n, ok := chunkCount(old); ok {
			c.dropParts(k, 1, n)
		}
	}
	return c.Inner.Delete(k)
}

// dropParts deletes the parts from..to (inclusive), ignoring errors: a part left behind is only wasted space.
func (c ChunkedSecrets) dropParts(k string, from, to int) {
	for i := from; i <= to; i++ {
		_ = c.Inner.Delete(chunkKey(k, i))
	}
}
