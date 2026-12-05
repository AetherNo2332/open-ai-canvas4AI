// 声明式协议插件的鉴权：实现已迁至 internal/generation，这里保留包内未导出转发以兼容现有测试与调用点。

package app

import (
	"net/http"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func applyProtocolAuth(req *http.Request, config providerConfig, auth protocol.ManifestAuth) error {
	return generation.ApplyProtocolAuth(req, config, auth)
}

func protocolCredentialField(config providerConfig, field string) string {
	return generation.ProtocolCredentialField(config, field)
}

func protocolAuthUsesSecretKey(auth protocol.ManifestAuth) bool {
	return generation.ProtocolAuthUsesSecretKey(auth)
}

func protocolRequestURL(baseURL string, spec protocol.RequestSpec) (string, error) {
	return generation.ProtocolRequestURL(baseURL, spec)
}
