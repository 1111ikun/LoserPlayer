package main

import (
	"errors"
	"strings"
)

func checkKeys(keys string) error {
	if keys == "" {
		return nil
	}
	seen := map[string]bool{}
	list := strings.Split(strings.ToLower(keys), ",")
	if len(list) != 6 {
		return errors.New("请按顺序填写 6 个快捷键，用英文逗号分隔")
	}
	for _, k := range list {
		k = strings.TrimSpace(k)
		if seen[k] || !(len(k) == 1 && strings.Contains("abcdefghijklmnopqrstuvwxyz0123456789", k) || k == "space" || k == "left" || k == "right" || k == "enter") || strings.Contains(" m s a i q p d t n u ", " "+k+" ") {
			return errors.New("快捷键不能重复或占用 M S A I Q P D T N U，可用单个字母、数字、SPACE、LEFT、RIGHT、ENTER")
		}
		seen[k] = true
	}
	return nil
}
