package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"testing"
)

func mp4Box(typ string, n uint64) []byte {
	b := make([]byte, 8)
	copy(b[4:], typ)
	if n <= 0xffffffff {
		binary.BigEndian.PutUint32(b, uint32(n))
	} else {
		binary.BigEndian.PutUint32(b, 1)
		b = binary.BigEndian.AppendUint64(b, n)
	}
	return b
}

func TestMP4SplitHeaders(t *testing.T) {
	const offset = 8 << 30
	head := bytes.Join([][]byte{mp4Box("ftyp", 8), mp4Box("wide", 8), mp4Box("mdat", offset-16)}, nil)
	x := new(mp4Index)
	for i, b := range head {
		x.observe(int64(i), offset+4096, []byte{b})
	}
	if !x.atTail(offset) || x.atTail(offset-1) || x.batch(offset, 128) != 0 {
		t.Fatal(x)
	}
	for i, b := range append(mp4Box("free", 8), mp4Box("moov", 4088)...) {
		x.observe(offset+int64(i), offset+4096, []byte{b})
	}
	if x.batch(offset+10, 10000) != 4086 || x.batch(offset+10, 127) != 127 {
		t.Fatal(x)
	}
	for _, b := range [][]byte{mp4Box("moov", 8), mp4Box("mdat", 0), mp4Box("mdat", 1<<63), mp4Box("moof", 8), mp4Box("mdat", mib)} {
		var skip mp4Index
		skip.observe(0, offset, append(mp4Box("ftyp", 8), b...))
		if !skip.stopped || skip.atTail(offset-1) {
			t.Fatal(skip)
		}
	}
}

type indexTransport struct {
	data  []byte
	calls int
}
type fragmented struct{ io.Reader }

func (f fragmented) Read(p []byte) (int, error) { return f.Reader.Read(p[:min(len(p), 4096)]) }
func (tr *indexTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var a, b int64
	tr.calls++
	if _, e := readTestRange(req.Header.Get("Range"), &a, &b); e != nil || req.Method != "GET" {
		return nil, fmt.Errorf("unexpected request")
	}
	b = min(b, a+4*mib-1, int64(len(tr.data))-1)
	return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {fmt.Sprintf("bytes %d-%d/%d", a, b, len(tr.data))}},
		ContentLength: b - a + 1, Body: io.NopCloser(fragmented{bytes.NewReader(tr.data[a : b+1])})}, nil
}

func TestMP4LargeIndexKeepsHeader(t *testing.T) {
	const offset, length = 12 * mib, 9 * mib
	tr := &indexTransport{data: make([]byte, offset+length)}
	copy(tr.data, append(mp4Box("ftyp", 8), mp4Box("mdat", offset-8)...))
	copy(tr.data[offset:], mp4Box("moov", length))
	for i := offset + 8; i < len(tr.data); i += 711 {
		tr.data[i] = byte(i)
	}
	s := openTestStream(t, "http://localhost")
	s.c.http.Transport = tr
	buf := make([]byte, 128*1024)
	read := func(pos int) int {
		n, e := s.readAt(buf, int64(pos))
		if e != nil || n <= 0 || !bytes.Equal(buf[:n], tr.data[pos:pos+n]) {
			t.Fatalf("at %d: %d, %v", pos, n, e)
		}
		return n
	}
	head := read(0)
	count := 0
	for i := offset; i < len(tr.data); count++ {
		i += read(i)
	}
	read(head)
	m := s.snapshot()
	t.Logf("9 MiB moov: %d decoder reads, %d video requests including head", count, tr.calls)
	if count > 150 || tr.calls != 4 || m.IndexReadMs < 1 || m.Received != m.Unique {
		t.Fatal(m)
	}
}
