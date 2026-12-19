//go:build android || ios

package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

var storageKey cipher.AEAD
var storageDomain []byte

func initStorage(b []byte, domain string) int32 {
	storageDomain = []byte(domain)
	block, err := aes.NewCipher(b)
	clear(b)
	if err != nil {
		return 0
	}
	storageKey, err = cipher.NewGCM(block)
	if err != nil {
		return 0
	}
	return 1
}

func localCrypt(data []byte, encrypt bool) ([]byte, error) {
	if storageKey == nil {
		return nil, errors.New("本机密钥不可用")
	}
	n := storageKey.NonceSize()
	context := storageDomain
	if encrypt {
		nonce := make([]byte, n)
		if _, err := rand.Read(nonce); err != nil {
			return nil, err
		}
		return storageKey.Seal(nonce, nonce, data, context), nil
	}
	if len(data) < n+storageKey.Overhead() {
		return nil, errors.New("本机数据已损坏")
	}
	return storageKey.Open(nil, data[:n], data[n:], context)
}
