package app

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"yingce/backend/internal/generation"
	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
	"yingce/backend/internal/repository"
)

// ReferenceMediaTransport 契约与归一化归属 internal/generation。
type ReferenceMediaTransport = generation.ReferenceMediaTransport

func normalizeReferenceMediaTransport(input *ReferenceMediaTransport) (*ReferenceMediaTransport, error) {
	return generation.NormalizeReferenceMediaTransport(input)
}

func resolveReferenceMediaTransport(channel, override *ReferenceMediaTransport) ReferenceMediaTransport {
	return generation.ResolveReferenceMediaTransport(channel, override)
}

func (s *Service) channelMediaTransport(id string) (*ReferenceMediaTransport, error) {
	record, err := s.repo.SystemSetting("channel_media_transport:" + id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var value ReferenceMediaTransport
	if err = json.Unmarshal([]byte(record.ValueJSON), &value); err != nil {
		return nil, errors.New("渠道参考素材发送方式配置无效")
	}
	return normalizeReferenceMediaTransport(&value)
}

func saveChannelMediaTransport(repo *repository.Repository, id, actor string, value *ReferenceMediaTransport) error {
	normalized, err := normalizeReferenceMediaTransport(value)
	if err != nil {
		return err
	}
	if normalized == nil {
		return nil
	}
	data, err := json.Marshal(normalized)
	if err != nil {
		return err
	}
	return repo.SaveSystemSetting(&model.SystemSetting{Key: "channel_media_transport:" + id, ValueJSON: string(data), UpdatedBy: actor})
}

// The channel and its transport policy commit together; omitted policy preserves the old value.
func (s *Service) saveChannelWithMediaTransport(channel *model.ModelChannel, actor string, value *ReferenceMediaTransport, create bool) error {
	return s.repo.Transaction(func(repo *repository.Repository) error {
		var err error
		if create {
			err = repo.Create(channel)
		} else {
			err = repo.Save(channel)
		}
		if err != nil {
			return err
		}
		return saveChannelMediaTransport(repo, channel.ID, actor, value)
	})
}

func (s *Service) decorateChannelMediaTransport(public *PublicModelChannel) error {
	value, err := s.channelMediaTransport(public.ID)
	if err != nil {
		return err
	}
	public.MediaTransport = value
	return nil
}

func hasExplicitMediaTransport(input canvasGenerationInput) bool {
	return generation.HasExplicitMediaTransport(input)
}

func validateReferenceTransportProtocol(ctx context.Context, input canvasGenerationInput) error {
	return generation.ValidateReferenceTransportProtocol(ctx, input)
}

func validateMediaTransportRequest(spec protocol.RequestSpec, input canvasGenerationInput) error {
	return generation.ValidateMediaTransportRequest(spec, input)
}

func referenceMediaPolicy(policy providerMediaHydrationPolicy, mode string, hasMask bool) (providerMediaHydrationPolicy, error) {
	updated, err := generation.ReferenceMediaPolicy(generation.MediaHydrationPolicy{
		ForceBase64:       policy.forceBase64,
		ExplicitTransport: policy.explicitTransport,
		RequireURL:        policy.requireURL,
		PreferURL:         policy.preferURL,
		ImageOnly:         policy.imageOnly,
		MaxBytes:          policy.maxBytes,
	}, mode, hasMask)
	return providerMediaHydrationPolicy{
		forceBase64:       updated.ForceBase64,
		explicitTransport: updated.ExplicitTransport,
		requireURL:        updated.RequireURL,
		preferURL:         updated.PreferURL,
		imageOnly:         updated.ImageOnly,
		maxBytes:          updated.MaxBytes,
	}, err
}
