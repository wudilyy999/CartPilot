// Package config 读取 VC_ 前缀的环境变量与挂载的密钥文件（docs/platform/11 §2）。
// 所有读取错误累积到 Err()，服务启动时一次性报告后退出，不使用静默默认值替代非法输入。
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

const prefix = "VC_"

type Env struct {
	lookup func(string) (string, bool)
	read   func(string) ([]byte, error)
	errs   []error
}

func FromOS() *Env { return &Env{lookup: os.LookupEnv, read: os.ReadFile} }

// FromMap 供测试使用，files 模拟挂载的密钥文件。
func FromMap(vars map[string]string, files map[string][]byte) *Env {
	return &Env{
		lookup: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		read: func(p string) ([]byte, error) {
			b, ok := files[p]
			if !ok {
				return nil, os.ErrNotExist
			}
			return b, nil
		},
	}
}

func (e *Env) fail(name string, err error) {
	e.errs = append(e.errs, fmt.Errorf("%s%s: %w", prefix, name, err))
}

func (e *Env) raw(name string) (string, bool) { return e.lookup(prefix + name) }

func (e *Env) String(name, def string) string {
	if v, ok := e.raw(name); ok {
		return v
	}
	return def
}

func (e *Env) Required(name string) string {
	v, ok := e.raw(name)
	if !ok || v == "" {
		e.fail(name, errors.New("未设置"))
	}
	return v
}

func (e *Env) Int(name string, def int) int {
	v, ok := e.raw(name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		e.fail(name, err)
	}
	return n
}

func (e *Env) Bool(name string, def bool) bool {
	v, ok := e.raw(name)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		e.fail(name, err)
	}
	return b
}

func (e *Env) Duration(name string, def time.Duration) time.Duration {
	v, ok := e.raw(name)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		e.fail(name, err)
	}
	return d
}

// List 读取逗号分隔的列表，忽略首尾空白。
func (e *Env) List(name string, def []string) []string {
	v, ok := e.raw(name)
	if !ok {
		return def
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Secret 读取 VC_<name>_FILE 指向的文件内容（去掉末尾换行）。密钥不允许直接放在环境变量里。
func (e *Env) Secret(name string) []byte {
	path := e.Required(name + "_FILE")
	if path == "" {
		return nil
	}
	b, err := e.read(path)
	if err != nil {
		e.fail(name+"_FILE", err)
		return nil
	}
	return []byte(strings.TrimRight(string(b), "\r\n"))
}

func (e *Env) Err() error { return errors.Join(e.errs...) }
