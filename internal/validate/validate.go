// Package validate 提供控制面的输入校验：域名、邮箱地址、口令强度与配额。
// 校验只做格式与边界判断，不访问网络，也不依赖引擎的规则实现。
package validate

import (
	"strings"
	"unicode"
)

// FieldError 描述某个字段未通过校验，接口层据此返回 400 与字段名。
type FieldError struct {
	Field   string
	Message string
}

func (e *FieldError) Error() string { return e.Field + ": " + e.Message }

func fieldErr(field, msg string) error { return &FieldError{Field: field, Message: msg} }

// Domain 规范化并校验域名：小写、去尾点、限制标签长度与 TLD 形态。
// 返回规范化后的域名，便于登记簿按唯一键去重。
func Domain(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(s, ".")))
	if v == "" {
		return "", fieldErr("domain", "域名不能为空")
	}
	if len(v) > 253 {
		return "", fieldErr("domain", "域名长度不能超过 253 个字符")
	}
	labels := strings.Split(v, ".")
	if len(labels) < 2 {
		return "", fieldErr("domain", "域名至少需要两级，例如 example.com")
	}
	for _, label := range labels {
		if label == "" {
			return "", fieldErr("domain", "域名中存在空的标签，请检查连续的点号")
		}
		if len(label) > 63 {
			return "", fieldErr("domain", "单个标签长度不能超过 63 个字符")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fieldErr("domain", "标签不能以连字符开头或结尾")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '-' {
				return "", fieldErr("domain", "标签只能包含小写字母、数字与连字符")
			}
		}
	}
	tld := labels[len(labels)-1]
	if len(tld) < 2 {
		return "", fieldErr("domain", "顶级域长度不足")
	}
	allDigits := true
	for _, r := range tld {
		if !unicode.IsDigit(r) {
			allDigits = false
			break
		}
	}
	if allDigits {
		return "", fieldErr("domain", "顶级域不能为纯数字，这通常是 IP 地址")
	}
	return v, nil
}

// Address 拆分并校验邮箱地址，返回规范化的小写地址。
func Address(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return "", fieldErr("address", "邮箱地址不能为空")
	}
	at := strings.LastIndex(v, "@")
	if at <= 0 || at == len(v)-1 {
		return "", fieldErr("address", "邮箱地址需要包含用户名与域名两部分")
	}
	local, domain := v[:at], v[at+1:]
	if len(local) > 64 {
		return "", fieldErr("address", "用户名部分不能超过 64 个字符")
	}
	for _, r := range local {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-/=?^_`{|}~.", r):
		default:
			return "", fieldErr("address", "用户名包含不允许的字符")
		}
	}
	if strings.HasPrefix(local, ".") || strings.HasSuffix(local, ".") || strings.Contains(local, "..") {
		return "", fieldErr("address", "用户名中的点号不能出现在开头、结尾或连续出现")
	}
	if _, err := Domain(domain); err != nil {
		return "", fieldErr("address", "域名部分不合法："+err.Error())
	}
	return v, nil
}

// Password 按长度与字符类别做强度校验，避免引擎侧直接拒绝导致接口语义模糊。
func Password(s string) error {
	if len(s) < 10 {
		return fieldErr("password", "口令至少需要 10 个字符")
	}
	if len(s) > 128 {
		return fieldErr("password", "口令不能超过 128 个字符")
	}
	var lower, upper, digit, symbol bool
	for _, r := range s {
		switch {
		case unicode.IsLower(r):
			lower = true
		case unicode.IsUpper(r):
			upper = true
		case unicode.IsDigit(r):
			digit = true
		default:
			symbol = true
		}
	}
	classes := 0
	for _, ok := range []bool{lower, upper, digit, symbol} {
		if ok {
			classes++
		}
	}
	if classes < 3 {
		return fieldErr("password", "口令需至少包含大写字母、小写字母、数字、符号中的三类")
	}
	return nil
}

// QuotaBytes 限制单个账号容量：下限 1 GiB，上限 1 TiB，避免误传 0 或天文数字。
func QuotaBytes(n int64) error {
	const (
		min = int64(1) << 30
		max = int64(1) << 40
	)
	if n < min {
		return fieldErr("quota_bytes", "容量不能小于 1 GiB")
	}
	if n > max {
		return fieldErr("quota_bytes", "容量不能大于 1 TiB")
	}
	return nil
}

// DisplayName 规范显示名：去首尾空白，限制长度，禁止控制字符。
func DisplayName(s string) (string, error) {
	v := strings.TrimSpace(s)
	if len([]rune(v)) > 64 {
		return "", fieldErr("display_name", "显示名不能超过 64 个字符")
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return "", fieldErr("display_name", "显示名不能包含控制字符")
		}
	}
	return v, nil
}
