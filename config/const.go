package config

import "time"

const (
	defaultTagName   = "mapstructure"
	defaultEnvDelim  = "_"
	defaultTimeout   = 10 * time.Second
	defaultDelim     = "."
	maskedRedaction  = "******"
	maxSecretFileLen = 1 << 20 // 1 MiB，防止读取超大文件或设备导致 OOM
)

// defaultFileResolverRoots 内置 secretfile 解析器默认允许的根目录白名单。
var defaultFileResolverRoots = []string{"/run/secrets", "/etc/secrets"}
