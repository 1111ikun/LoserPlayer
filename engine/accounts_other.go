//go:build !windows && !android && !ios

package main

import "errors"

func localCrypt([]byte, bool) ([]byte, error) {
	return nil, errors.New("仅 Windows 支持系统加密，本次不会保存账号")
}
func backupDialog(bool) (string, error) {
	return "", errors.New("请在 Windows 客户端导入导出")
}

func folderDialog() (string, error) {
	return "", errors.New("请直接填写缓存目录")
}
