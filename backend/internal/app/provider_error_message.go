package app

import "yingce/backend/internal/generation"

func providerErrorDetail(raw string) string {
	return generation.ErrorDetail(raw)
}

func providerErrorWithDetail(fallback, raw string) string {
	return generation.ErrorWithDetail(fallback, raw)
}

func appendProviderErrorDetail(fallback, raw string) string {
	return generation.AppendErrorDetail(fallback, raw)
}
