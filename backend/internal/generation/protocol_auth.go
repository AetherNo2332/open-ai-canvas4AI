package generation

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/volcengine/volc-sdk-golang/base"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

var channelAPIPrefixes = []string{"/api/plan/v3", "/api/v3", "/api/v1", "/v1beta", "/v1", "/v2", "/v3"}

// ChannelAPIURL 是 Provider 请求拼接 URL 的统一入口。
func ChannelAPIURL(baseURL string, path string) string {
	return APIURLWithDefaultPrefix(baseURL, path, "/v1")
}

// ChannelAPIURLForProtocol 按协议决定默认版本前缀（Gemini 用 /v1beta，其余用 /v1）。
func ChannelAPIURLForProtocol(baseURL string, path string, interfaceType model.ChannelInterfaceType) string {
	if interfaceType == model.ChannelInterfaceAgnesVideo && strings.HasPrefix(strings.TrimSpace(path), "/agnesapi") {
		baseParsed, err := url.Parse(strings.TrimSpace(baseURL))
		requestPath, pathErr := url.Parse(strings.TrimSpace(path))
		if err == nil && pathErr == nil && baseParsed.Scheme != "" && baseParsed.Host != "" && strings.HasPrefix(requestPath.Path, "/") {
			baseParsed.Path = requestPath.Path
			baseParsed.RawPath = requestPath.RawPath
			baseParsed.RawQuery = requestPath.RawQuery
			baseParsed.Fragment = ""
			return baseParsed.String()
		}
	}
	defaultPrefix := "/v1"
	if interfaceType == model.ChannelInterfaceGeminiVeo || interfaceType == model.ChannelInterfaceGeminiImage {
		defaultPrefix = "/v1beta"
	}
	return APIURLWithDefaultPrefix(baseURL, path, defaultPrefix)
}

// GeminiVeoURL 构建 Gemini /v1beta 默认路径。
func GeminiVeoURL(baseURL string, path string) string {
	return APIURLWithDefaultPrefix(baseURL, path, "/v1beta")
}

// APIURLWithDefaultPrefix 拼接渠道 BaseURL 与相对请求路径，优先保留路径中的显式版本前缀。
func APIURLWithDefaultPrefix(baseURL string, path string, defaultPrefix string) string {
	baseText := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	requestPath := strings.TrimSpace(path)
	if requestPath == "" {
		return baseText
	}
	if !strings.HasPrefix(requestPath, "/") {
		requestPath = "/" + requestPath
	}
	requestPrefix := requestAPIPathPrefix(requestPath)
	basePrefix := baseAPIPathPrefix(baseText)
	if requestPrefix != "" {
		if basePrefix == requestPrefix {
			return baseText + strings.TrimPrefix(requestPath, requestPrefix)
		}
		return strings.TrimSuffix(baseText, basePrefix) + requestPath
	}
	if basePrefix != "" {
		return baseText + requestPath
	}
	return baseText + defaultPrefix + requestPath
}

func requestAPIPathPrefix(value string) string {
	lower := strings.ToLower(value)
	for _, prefix := range channelAPIPrefixes {
		if lower == prefix || strings.HasPrefix(lower, prefix+"/") || strings.HasPrefix(lower, prefix+"?") || strings.HasPrefix(lower, prefix+"#") {
			return prefix
		}
	}
	return ""
}

func baseAPIPathPrefix(value string) string {
	lower := strings.ToLower(strings.TrimRight(value, "/"))
	for _, prefix := range channelAPIPrefixes {
		if lower == prefix || strings.HasSuffix(lower, prefix) {
			return prefix
		}
	}
	return ""
}

// ProtocolRequestURL 结合 RequestSpec 构造最终出站 URL 并附加查询参数。
func ProtocolRequestURL(baseURL string, spec protocol.RequestSpec) (string, error) {
	if !spec.OriginPath {
		return protocol.AppendQuery(ChannelAPIURL(baseURL, spec.Path), spec.Query)
	}
	baseParsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || baseParsed.Scheme == "" || baseParsed.Host == "" {
		return "", fmt.Errorf("协议根路径请求的 Base URL 无效")
	}
	requestPath, err := url.Parse(spec.Path)
	if err != nil || !strings.HasPrefix(requestPath.Path, "/") {
		return "", fmt.Errorf("协议根路径请求必须使用绝对路径")
	}
	baseParsed.Path = requestPath.Path
	baseParsed.RawPath = requestPath.RawPath
	baseParsed.RawQuery = requestPath.RawQuery
	baseParsed.Fragment = ""
	return protocol.AppendQuery(baseParsed.String(), spec.Query)
}

// SameProviderOrigin 判断下载链接是否与渠道 BaseURL 同源。
func SameProviderOrigin(baseURL string, rawURL string) bool {
	baseParsed, baseErr := url.Parse(strings.TrimSpace(baseURL))
	target, targetErr := url.Parse(strings.TrimSpace(rawURL))
	if baseErr != nil || targetErr != nil || baseParsed.Scheme == "" || baseParsed.Host == "" || target.Scheme == "" || target.Host == "" {
		return false
	}
	return strings.EqualFold(baseParsed.Scheme, target.Scheme) && strings.EqualFold(baseParsed.Host, target.Host)
}

// ApplyProviderAuth 按渠道 APIFormat 写入基础鉴权头。
func ApplyProviderAuth(req *http.Request, config Config) {
	if config.APIFormat == "claude" {
		req.Header.Set("x-api-key", config.APIKey)
		req.Header.Set("anthropic-version", "2023-06-01")
		return
	}
	if config.APIFormat == "gemini" {
		req.Header.Set("x-goog-api-key", config.APIKey)
		return
	}
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
}

// ApplyProtocolAuth 为声明式协议请求写入凭证或计算签名（SigV4 / TC3 / Volcengine-V4）。
func ApplyProtocolAuth(req *http.Request, config Config, auth protocol.ManifestAuth) error {
	typeName := strings.ToLower(strings.TrimSpace(auth.Type))
	if typeName == "" {
		ApplyProviderAuth(req, config)
		return nil
	}
	credential := ProtocolCredentialField(config, auth.Field)
	switch typeName {
	case "none":
		return nil
	case "bearer":
		prefix := kernel.DefaultString(auth.Prefix, "Bearer ")
		req.Header.Set(kernel.DefaultString(strings.TrimSpace(auth.Header), "Authorization"), prefix+credential)
		return nil
	case "header", "api-key", "apikey":
		header := strings.TrimSpace(auth.Header)
		if header == "" {
			return errors.New("插件 header 鉴权缺少 header 名称")
		}
		req.Header.Set(header, auth.Prefix+credential)
		return nil
	case "query":
		name := kernel.DefaultString(strings.TrimSpace(auth.Query), strings.TrimSpace(auth.Field))
		if name == "" {
			return errors.New("插件 query 鉴权缺少参数名")
		}
		query := req.URL.Query()
		query.Set(name, auth.Prefix+credential)
		req.URL.RawQuery = query.Encode()
		return nil
	case "basic":
		req.SetBasicAuth(kernel.DefaultString(auth.Username, credential), ProtocolCredentialField(config, auth.SecretField))
		return nil
	case "anthropic":
		req.Header.Set(kernel.DefaultString(auth.Header, "x-api-key"), credential)
		if req.Header.Get("anthropic-version") == "" {
			req.Header.Set("anthropic-version", "2023-06-01")
		}
		return nil
	case "google-api-key", "gemini":
		req.Header.Set(kernel.DefaultString(auth.Header, "x-goog-api-key"), credential)
		return nil
	case "volcengine-v4", "aws-sigv4", "tc3":
		return applySignedProtocolAuth(req, typeName, credential, ProtocolCredentialField(config, auth.SecretField), auth)
	default:
		return fmt.Errorf("插件声明了尚未启用的鉴权驱动 %s", auth.Type)
	}
}

func applySignedProtocolAuth(req *http.Request, typeName, accessKey, secretKey string, auth protocol.ManifestAuth) error {
	switch typeName {
	case "volcengine-v4":
		if accessKey == "" || secretKey == "" {
			return errors.New("火山引擎 V4 鉴权需要 Access Key 和 Secret Key")
		}
		svc := strings.TrimSpace(auth.Service)
		if svc == "" {
			return errors.New("火山引擎 V4 鉴权缺少 service")
		}
		credentials := base.Credentials{
			AccessKeyID: accessKey, SecretAccessKey: secretKey,
			Region: kernel.DefaultString(strings.TrimSpace(auth.Region), "cn-north-1"), Service: svc,
		}
		*req = *credentials.Sign(req)
		return nil
	case "aws-sigv4":
		return signProtocolAWSV4(req, accessKey, secretKey, auth)
	case "tc3":
		return signProtocolTC3(req, accessKey, secretKey, auth)
	default:
		return fmt.Errorf("插件声明了尚未启用的鉴权驱动 %s", auth.Type)
	}
}

func signProtocolAWSV4(req *http.Request, accessKey, secretKey string, auth protocol.ManifestAuth) error {
	if strings.TrimSpace(accessKey) == "" || strings.TrimSpace(secretKey) == "" {
		return errors.New("AWS SigV4 鉴权需要 Access Key ID 和 Secret Access Key")
	}
	serviceName := kernel.DefaultString(strings.TrimSpace(auth.Service), "bedrock")
	region := resolveAWSRegion(req.URL.Hostname(), serviceName, auth.Region)
	if region == "" {
		return errors.New("AWS SigV4 鉴权无法从 Base URL 推断 region，请使用包含区域的 Bedrock Runtime 地址")
	}
	payload, err := protocolRequestPayload(req)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	amzDate, dateStamp := now.Format("20060102T150405Z"), now.Format("20060102")
	payloadHash := sha256Hex(payload)
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	canonicalHeaders, signedHeaders := protocolCanonicalHeaders(req)
	canonicalRequest := strings.Join([]string{
		req.Method, kernel.DefaultString(req.URL.EscapedPath(), "/"), req.URL.Query().Encode(), canonicalHeaders, signedHeaders, payloadHash,
	}, "\n")
	scope := strings.Join([]string{dateStamp, region, serviceName, "aws4_request"}, "/")
	stringToSign := strings.Join([]string{"AWS4-HMAC-SHA256", amzDate, scope, sha256Hex([]byte(canonicalRequest))}, "\n")
	signingKey := protocolHMAC(protocolHMAC(protocolHMAC(protocolHMAC([]byte("AWS4"+secretKey), dateStamp), region), serviceName), "aws4_request")
	signature := hex.EncodeToString(protocolHMAC(signingKey, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, scope, signedHeaders, signature))
	return nil
}

func resolveAWSRegion(hostname, serviceName, configured string) string {
	if region := strings.TrimSpace(configured); region != "" {
		return region
	}
	parts := strings.Split(strings.ToLower(hostname), ".")
	for index, part := range parts {
		if strings.HasPrefix(part, serviceName) && index+1 < len(parts) {
			return parts[index+1]
		}
	}
	return ""
}

func signProtocolTC3(req *http.Request, secretID, secretKey string, auth protocol.ManifestAuth) error {
	if strings.TrimSpace(secretID) == "" || strings.TrimSpace(secretKey) == "" {
		return errors.New("腾讯云 TC3 鉴权需要 SecretId 和 SecretKey")
	}
	serviceName := kernel.DefaultString(strings.TrimSpace(auth.Service), "hunyuan")
	payload, err := protocolRequestPayload(req)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	timestamp, dateStamp := now.Unix(), now.Format("2006-01-02")
	contentType := kernel.DefaultString(req.Header.Get("Content-Type"), "application/json")
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TC-Timestamp", strconv.FormatInt(timestamp, 10))
	if region := strings.TrimSpace(auth.Region); region != "" {
		req.Header.Set("X-TC-Region", region)
	}
	canonicalHeaders := "content-type:" + strings.ToLower(strings.TrimSpace(contentType)) + "\n" + "host:" + strings.ToLower(req.URL.Host) + "\n"
	signedHeaders := "content-type;host"
	canonicalRequest := strings.Join([]string{req.Method, kernel.DefaultString(req.URL.EscapedPath(), "/"), req.URL.Query().Encode(), canonicalHeaders, signedHeaders, sha256Hex(payload)}, "\n")
	scope := dateStamp + "/" + serviceName + "/tc3_request"
	stringToSign := strings.Join([]string{"TC3-HMAC-SHA256", strconv.FormatInt(timestamp, 10), scope, sha256Hex([]byte(canonicalRequest))}, "\n")
	signingKey := protocolHMAC(protocolHMAC(protocolHMAC([]byte("TC3"+secretKey), dateStamp), serviceName), "tc3_request")
	signature := hex.EncodeToString(protocolHMAC(signingKey, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("TC3-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", secretID, scope, signedHeaders, signature))
	return nil
}

func protocolRequestPayload(req *http.Request) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	reader := req.Body
	if req.GetBody != nil {
		var err error
		if reader, err = req.GetBody(); err != nil {
			return nil, err
		}
		defer reader.Close()
	}
	data, err := io.ReadAll(reader)
	if req.GetBody == nil {
		req.Body = io.NopCloser(bytes.NewReader(data))
	}
	return data, err
}

func protocolCanonicalHeaders(req *http.Request) (string, string) {
	values := map[string]string{"host": strings.ToLower(req.URL.Host)}
	for name, entries := range req.Header {
		lower := strings.ToLower(strings.TrimSpace(name))
		if lower == "authorization" || lower == "user-agent" || lower == "content-length" || lower == "expect" {
			continue
		}
		cleaned := make([]string, 0, len(entries))
		for _, entry := range entries {
			cleaned = append(cleaned, strings.Join(strings.Fields(entry), " "))
		}
		values[lower] = strings.Join(cleaned, ",")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var canonical strings.Builder
	for _, key := range keys {
		canonical.WriteString(key)
		canonical.WriteByte(':')
		canonical.WriteString(values[key])
		canonical.WriteByte('\n')
	}
	return canonical.String(), strings.Join(keys, ";")
}

func protocolHMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func sha256Hex(value []byte) string {
	hash := sha256.Sum256(value)
	return hex.EncodeToString(hash[:])
}

// ProtocolCredentialField 从 Config 读取主密钥或 SecretKey。
func ProtocolCredentialField(config Config, field string) string {
	if protocolCredentialFieldIsSecret(field) {
		return strings.TrimSpace(config.SecretKey)
	}
	return strings.TrimSpace(config.APIKey)
}

func protocolCredentialFieldIsSecret(field string) bool {
	switch strings.ToLower(strings.TrimSpace(field)) {
	case "secretkey", "secret_key", "secret":
		return true
	default:
		return false
	}
}

// ProtocolAuthUsesSecretKey 判断插件鉴权是否需要第二把密钥（SecretKey）。
func ProtocolAuthUsesSecretKey(auth protocol.ManifestAuth) bool {
	if strings.TrimSpace(auth.Type) == "" || strings.EqualFold(strings.TrimSpace(auth.Type), "none") {
		return false
	}
	return protocolCredentialFieldIsSecret(auth.SecretField)
}
