package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stored only in network.dat, alongside the private service URL. Neither
// credential is present in dmLabel or passed through the playback bridge.
type dmAuth struct {
	AppID, AppSecret string
}

func (a dmAuth) valid() bool {
	for _, s := range []string{a.AppID, a.AppSecret} {
		if len(s) == 0 || len(s) > 512 {
			return false
		}
		for _, r := range s {
			if r < '!' || r > '~' {
				return false
			}
		}
	}
	return true
}

func (s dmProvider) official() bool {
	u, err := url.Parse(s.Base)
	return err == nil && strings.EqualFold(strings.TrimSuffix(u.Hostname(), "."), "api.dandanplay.net")
}

// https://doc.dandanplay.com/open/ — the signature includes the decoded
// request path (including a provider prefix), never the host or query.
func (a dmAuth) sign(req *http.Request, now time.Time) error {
	if req.URL.Scheme != "https" || !a.valid() {
		return dmServiceError("请检查弹幕源的 HTTPS 地址和签名凭据")
	}
	ts := strconv.FormatInt(now.Unix(), 10)
	sum := sha256.Sum256([]byte(a.AppID + ts + req.URL.Path + a.AppSecret))
	req.Header.Set("X-AppId", a.AppID)
	req.Header.Set("X-Timestamp", ts)
	req.Header.Set("X-Signature", base64.StdEncoding.EncodeToString(sum[:]))
	return nil
}

// Don't retry a failing authorization, tunnel or rate limit on every API route.
// Service-supplied error bodies/headers may include private paths or tokens.
type dmServiceError string

func (e dmServiceError) Error() string { return string(e) }
func dmStop(err error) bool {
	var service dmServiceError
	return errors.As(err, &service)
}

func dmConnectionError(err error) error {
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var timeout net.Error
	switch {
	case errors.As(err, &dns):
		return dmServiceError("弹幕源域名无法解析，请检查地址和网络")
	case errors.As(err, &cert):
		return dmServiceError("弹幕源证书无效，请联系服务提供方")
	case errors.As(err, &timeout) && timeout.Timeout():
		return errors.New("弹幕源响应超时，请稍后重试")
	}
	return errDanmu
}
func dmResponseError(r *http.Response) error {
	if r.StatusCode >= 300 && r.StatusCode < 400 {
		return dmServiceError("弹幕服务要求重定向，请填写最终接口地址")
	}
	switch r.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		switch strings.ToLower(strings.TrimSpace(r.Header.Get("X-Error-Message"))) {
		case "invalid timestamp":
			return dmServiceError("签名时间无效，请同步设备时间")
		case "invalid signature", "invalid appid", "invalid appsecret":
			return dmServiceError("签名验证失败，请核对 AppId、AppSecret 和服务路径")
		case "missing authentication headers":
			return dmServiceError("该来源需要授权，请开启签名验证")
		}
		return dmServiceError(fmt.Sprintf("弹幕源拒绝访问（HTTP %d），请检查地址和授权", r.StatusCode))
	case http.StatusTooManyRequests:
		return dmServiceError("弹幕源请求过多，请稍后重试（HTTP 429）")
	case 530:
		return dmServiceError("弹幕源暂时无法连接上游（HTTP 530），请稍后重试或换源")
	}
	return fmt.Errorf("弹幕接口返回 HTTP %d，请检查服务地址", r.StatusCode)
}
