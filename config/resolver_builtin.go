package config

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// secretFileResolver 内置只读文件引用解析器（scheme = "secretfile"）。
// 基于 Go 1.26 os.Root 实施根目录白名单沙箱、常规文件校验与 1 MiB 体积上限保护。
type secretFileResolver struct {
	roots []string
}

func newSecretFileResolver(roots []string) Resolver {
	cleaned := make([]string, 0, len(roots))
	for _, r := range roots {
		abs, err := filepath.Abs(r)
		if err != nil {
			continue
		}
		cleaned = append(cleaned, filepath.Clean(abs))
	}
	return &secretFileResolver{roots: cleaned}
}

func (r *secretFileResolver) Scheme() string {
	return "secretfile"
}

func (r *secretFileResolver) Resolve(ctx context.Context, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	rawPath, rawMode, err := parseSecretFileTarget(target)
	if err != nil {
		return "", err
	}

	rootDir, relPath, err := r.matchAllowedRoot(rawPath)
	if err != nil {
		return "", err
	}

	data, err := readRegularFileInRoot(rootDir, relPath)
	if err != nil {
		return "", err
	}

	if rawMode {
		return string(data), nil
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

func parseSecretFileTarget(target string) (filePath string, rawMode bool, err error) {
	rawPath, queryStr, hasQuery := strings.Cut(target, "?")
	filePath = strings.TrimSpace(rawPath)
	if filePath == "" {
		return "", false, fmt.Errorf("empty file path")
	}

	if hasQuery {
		vals, parseErr := url.ParseQuery(queryStr)
		if parseErr != nil {
			return "", false, fmt.Errorf("invalid query %q: %w", queryStr, parseErr)
		}
		rawMode = strings.EqualFold(vals.Get("raw"), "true")
	}
	return filePath, rawMode, nil
}

func (r *secretFileResolver) matchAllowedRoot(filePath string) (rootDir, relPath string, err error) {
	if len(r.roots) == 0 {
		return "", "", fmt.Errorf("no allowed root directories configured")
	}
	if !filepath.IsAbs(filePath) {
		return "", "", fmt.Errorf("secret file path %q must be absolute", filePath)
	}
	cleaned := filepath.Clean(filePath)
	for _, root := range r.roots {
		rel, relErr := filepath.Rel(root, cleaned)
		if relErr != nil {
			continue
		}
		if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		return root, rel, nil
	}
	return "", "", fmt.Errorf("path %q is outside allowed secret roots", filePath)
}

func readRegularFileInRoot(rootDir, relPath string) ([]byte, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open root %q: %w", rootDir, err)
	}
	defer root.Close()

	f, err := root.Open(relPath)
	if err != nil {
		return nil, fmt.Errorf("open secret file %q: %w", relPath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat secret file %q: %w", relPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("secret file %q is not a regular file", relPath)
	}

	data, err := io.ReadAll(io.LimitReader(f, maxSecretFileLen+1))
	if err != nil {
		return nil, fmt.Errorf("read secret file %q: %w", relPath, err)
	}
	if len(data) > maxSecretFileLen {
		return nil, fmt.Errorf("secret file %q exceeds limit of %d bytes", relPath, maxSecretFileLen)
	}
	return data, nil
}

// envResolver 内置环境变量引用解析器（scheme = "env"）。
// 禁止读取 CONFIG_* 引导变量，未设置时立即 Fail-Fast。
type envResolver struct{}

func (envResolver) Scheme() string {
	return "env"
}

func (envResolver) Resolve(ctx context.Context, target string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	name := strings.TrimSpace(target)
	if name == "" {
		return "", fmt.Errorf("empty env var name")
	}
	if isBootstrapEnvKey(name) {
		return "", fmt.Errorf("access to bootstrap env %q is forbidden", name)
	}
	val, ok := os.LookupEnv(name)
	if !ok {
		return "", fmt.Errorf("env var %q is not set", name)
	}
	return val, nil
}
