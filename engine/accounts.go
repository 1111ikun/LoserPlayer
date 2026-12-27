package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// These records stay on the Go side; only accountLabel crosses the UI bridge.
type accountLabel struct{ ID, Server, Name, User string }
type accountRecord struct {
	accountLabel
	UID, Token, Device string
	Shared             bool `json:",omitempty"`
}
type vault struct {
	Version  int
	Active   string
	Accounts []accountRecord
}
type accountView struct {
	LoginID        int64
	Profiles       []accountLabel
	Active, Notice string
}

var vaultMu sync.Mutex

const backupVersion = "LoserPlayer-accounts-v1\n"
const limitVault = 4 * mib

func profileKey(server, uid string) string {
	hash := sha256.Sum256([]byte(server + "\x00" + uid))
	return hex.EncodeToString(hash[:16])
}
func (v *vault) index(id string) int {
	return slices.IndexFunc(v.Accounts, func(a accountRecord) bool { return a.ID == id })
}
func (v *vault) put(a accountRecord) {
	if i := v.index(a.ID); i >= 0 {
		v.Accounts[i] = a
	} else {
		v.Accounts = append(v.Accounts, a)
	}
}
func (v *vault) view(notice string) accountView {
	out := accountView{Active: v.Active, Notice: notice}
	for _, a := range v.Accounts {
		out.Profiles = append(out.Profiles, a.accountLabel)
	}
	return out
}
func parseVault(raw []byte) (vault, error) {
	var v vault
	invalid := errors.New("账号文件格式不正确或版本不兼容")
	if len(raw) > limitVault || json.Unmarshal(raw, &v) != nil || v.Version != 1 || len(v.Accounts) > 100 {
		return vault{}, invalid
	}
	seen := map[string]bool{}
	for _, a := range v.Accounts {
		u, err := serverURL(a.Server)
		if err != nil || u.String() != a.Server || a.ID != profileKey(a.Server, a.UID) || seen[a.ID] || a.User == "" || a.UID == "" || a.Token == "" || len(a.Token) > 32768 || strings.ContainsAny(a.Token+a.UID+a.Name+a.User, "\r\n\x00") {
			return vault{}, invalid
		}
		if b, e := hex.DecodeString(a.Device); e != nil || len(b) != 16 {
			return vault{}, invalid
		}
		seen[a.ID] = true
	}
	if !seen[v.Active] {
		v.Active = ""
	}
	return v, nil
}
func readVaultFile(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readLimited(f, limitVault+64*1024)
}
func vaultPath() (string, error) {
	root, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "LoserPlayer", "accounts.dat"), nil
}
func loadVault() (vault, error) {
	path, err := vaultPath()
	if err != nil {
		return vault{}, err
	}
	raw, err := readVaultFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return vault{Version: 1}, nil
	}
	if err != nil {
		return vault{}, errors.New("无法读取本机账号文件")
	}
	clear, err := localCrypt(raw, false)
	if err != nil {
		return vault{}, err
	}
	return parseVault(clear)
}
func atomicSave(path string, raw []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".lp-account-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
func (v *vault) save() error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err = parseVault(raw); err != nil {
		return err
	}
	enc, err := localCrypt(raw, true)
	if err != nil {
		return err
	}
	path, err := vaultPath()
	if err != nil || os.MkdirAll(filepath.Dir(path), 0700) != nil || atomicSave(path, enc) != nil {
		return errors.New("本机账号写入失败")
	}
	return nil
}
func backupAEAD(password string, salt []byte) (cipher.AEAD, error) {
	if utf8.RuneCountInString(password) < 10 || len(password) > 1024 {
		return nil, errors.New("备份口令至少 10 个字符")
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, 600000, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
func encryptBackup(v vault, password string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err = rand.Read(salt); err != nil {
		return nil, err
	}
	aead, err := backupAEAD(password, salt)
	if err != nil {
		return nil, err
	}
	prefix := append([]byte(backupVersion), salt...)
	return append(prefix, aead.Seal(nil, nil, raw, prefix)...), nil
}
func decryptBackup(raw []byte, password string) (vault, error) {
	n := len(backupVersion) + 16
	if len(raw) < n+28 || !strings.HasPrefix(string(raw[:len(backupVersion)]), backupVersion) {
		return vault{}, errors.New("请选择 Loser Player 的 .lpvault 加密备份")
	}
	aead, err := backupAEAD(password, raw[len(backupVersion):n])
	if err != nil {
		return vault{}, err
	}
	clear, err := aead.Open(nil, nil, raw[n:], raw[:n])
	if err != nil {
		return vault{}, errors.New("备份口令错误或文件已损坏")
	}
	return parseVault(clear)
}
func remember(c *client, q command) (accountView, error) {
	vaultMu.Lock()
	defer vaultMu.Unlock()
	v, err := loadVault()
	if err != nil {
		return accountView{}, err
	}
	name := strings.TrimSpace(q.Text)
	if name == "" {
		name = c.root.Host
	}
	id := profileKey(c.root.String(), c.user)
	v.put(accountRecord{accountLabel{id, c.root.String(), name, q.User}, c.user, c.token, c.device, c.shared})
	v.Active = id
	return v.view(""), v.save()
}
func prepareLogin(c *client) {
	go func() {
		if v, err := readSettings(); err == nil {
			pruneHistory(v.HistoryDays)
		}
	}()
	c.loginID = seq.Add(1)
	c.setupImages()
}
func use(c *client) {
	prepareLogin(c)
	if previous := current.Swap(c); previous != nil {
		previous.cancel()
		previous.http.CloseIdleConnections()
	}
}

// Validate the saved token, not a password. Some Emby 4.8 installations
// respond 500 to /Users/Me for a valid token. Both MG and Emby accept /Users/{id}.
func (c *client) resumeIdentity(ctx context.Context) error {
	var me viewUser
	err := c.call(ctx, c.path(), nil, &me)
	var status apiStatus
	if (err == nil && me.Id == "") || (errors.As(err, &status) && (status == 404 || status == 405 || status == 501 || status == 500 || status == 403)) {
		me = viewUser{}
		err = c.call(ctx, "/Users/Me", nil, &me)
	}
	if errors.Is(err, errUnauthorized) {
		return errors.New("保存的登录已过期，请重新登录")
	}
	if err != nil {
		return err
	}
	if me.Id == "" || me.Id != c.user {
		return errors.New("用户身份不一致，请重新登录")
	}
	c.viewOrder = me.orderedViews()
	return nil
}

func accounts(q command) (any, error) {
	vaultMu.Lock()
	defer vaultMu.Unlock()
	v, err := loadVault()
	if err != nil {
		return nil, err
	}
	switch q.Op {
	case "profiles":
		return v.view(""), nil
	case "export", "import":
		export := q.Op == "export"
		if export && len(v.Accounts) == 0 {
			return nil, errors.New("请先保存账号")
		}
		if utf8.RuneCountInString(q.Password) < 10 {
			return nil, errors.New("备份口令至少 10 个字符")
		}
		path, err := backupDialog(export)
		if err != nil {
			return nil, err
		}
		if path == "" {
			return v.view("已取消"), nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".lpvault") {
			return nil, errors.New("请选择 .lpvault 文件")
		}
		if export {
			b, err := encryptBackup(v, q.Password)
			if err != nil {
				return nil, err
			}
			if atomicSave(path, b) != nil {
				return nil, errors.New("备份写入失败，请检查目录权限")
			}
			return v.view(fmt.Sprintf("已导出 %d 个账号", len(v.Accounts))), nil
		}
		raw, err := readVaultFile(path)
		if err != nil {
			return nil, errors.New("读取备份失败")
		}
		imported, err := decryptBackup(raw, q.Password)
		if err != nil {
			return nil, err
		}
		n := 0
		for _, a := range imported.Accounts {
			if v.index(a.ID) < 0 {
				v.put(a)
				n++
			}
		}
		if n > 0 {
			if err := v.save(); err != nil {
				return nil, err
			}
		}
		return v.view(fmt.Sprintf("已导入 %d 个账号，跳过 %d 个本机已有账号", n, len(imported.Accounts)-n)), nil
	}
	i := v.index(q.ID)
	if i < 0 {
		return nil, errors.New("未找到保存的账号")
	}
	a := v.Accounts[i]
	switch q.Op {
	case "forget":
		if c := current.Load(); c != nil {
			c.invalidatePeer(q.ID)
		}
		if c := current.Load(); c != nil && profileKey(c.root.String(), c.user) == q.ID {
			c.saved.Store(false)
		}
		discardHome(q.ID)
		if u, err := serverURL(a.Server); err == nil {
			_ = os.Remove(displayPath(&client{root: u, user: a.UID}))
			dropFollowing(&client{root: u, user: a.UID})
		}
		v.Accounts = slices.Delete(v.Accounts, i, i+1)
		if v.Active == a.ID {
			v.Active = ""
		}
		return v.view("已从本机移除此账号"), v.save()
	case "switch":
		c, err := newClient(a.Server)
		if err != nil {
			return nil, err
		}
		c.device, c.user, c.token = a.Device, a.UID, a.Token
		c.userName, c.shared = a.User, a.Shared
		ctx, cancel := context.WithTimeout(c.ctx, 8*time.Second)
		defer cancel()
		if err := c.resumeIdentity(ctx); err != nil {
			c.cancel()
			c.network.active.Load().close()
			return nil, err
		}
		if v.Active != a.ID {
			v.Active = a.ID
			if err := v.save(); err != nil {
				c.cancel()
				c.network.active.Load().close()
				return nil, err
			}
		}
		c.saved.Store(true)
		use(c)
		view := v.view("")
		view.LoginID = c.loginID
		return view, nil
	}
	return nil, errors.New("未知账号操作")
}
