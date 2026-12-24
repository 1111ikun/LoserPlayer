package main

/*
#include <stdlib.h>
#include <stdint.h>
*/
import "C"
import (
	"encoding/json"
	"unsafe"
)

// Keep all credentials, HTTP clients and cache files on the Go side. Only
// short-lived value copies cross the ABI; no Go pointers escape the call.
//
//export LPCall
func LPCall(raw *C.char) *C.char {
	var req command
	req.Settings = defaults()
	req.Settings.Percent = 0
	var reply any
	err := json.Unmarshal([]byte(C.GoString(raw)), &req)
	if err == nil {
		reply, err = dispatch(req)
	}
	if err != nil {
		reply = map[string]string{"error": err.Error()}
	}
	b, _ := json.Marshal(reply)
	return C.CString(string(b))
}

// Avoid wrapping JPEG/WebP/PNG bytes in base64 and JSON on every hit.
//
//export LPImage
func LPImage(raw *C.char, length *C.int) *C.char {
	var q command
	if length == nil || json.Unmarshal([]byte(C.GoString(raw)), &q) != nil || q.LoginID <= 0 {
		return nil
	}
	c := current.Load()
	if c == nil || c.loginID != q.LoginID {
		return nil
	}
	c, err := c.route(&q)
	if err != nil {
		return nil
	}
	data, err := c.artwork(q)
	if err != nil || len(data) == 0 {
		return nil
	}
	*length = C.int(len(data))
	return (*C.char)(C.CBytes(data))
}

//export LPFree
func LPFree(s *C.char) { C.free(unsafe.Pointer(s)) }

//export LPRead
func LPRead(key C.int64_t, offset C.int64_t, dst *C.char, length C.int) C.int {
	s := lookup(int64(key))
	if s == nil || dst == nil || length <= 0 || length > 1<<24 || offset < 0 {
		return -1
	}
	data := unsafe.Slice((*byte)(unsafe.Pointer(dst)), int(length))
	n, err := s.readAt(data, int64(offset))
	if err != nil && n == 0 {
		return -1
	}
	return C.int(n)
}

//export LPCancel
func LPCancel(key C.int64_t) {
	if s := lookup(int64(key)); s != nil {
		s.cancel()
		go s.finish() // fsync away from the UI thread
	}
}

func main() {}
