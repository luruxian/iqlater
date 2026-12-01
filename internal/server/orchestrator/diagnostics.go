package orchestrator

import (
	"sort"
	"time"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/objects"
)

type AssociationCacheEntrySnapshot struct {
	CompanyID               int                         `json:"companyId"`
	ModelID                 string                      `json:"modelId"`
	Associations            []*objects.ModelAssociation `json:"associations"`
	CandidateCount          int                         `json:"candidateCount"`
	ChannelCount            int                         `json:"channelCount"`
	LatestChannelUpdateTime time.Time                   `json:"latestChannelUpdateTime"`
	LatestModelUpdateTime   time.Time                   `json:"latestModelUpdateTime"`
	ChannelCacheVersion     int64                       `json:"channelCacheVersion"`
	CachedAt                time.Time                   `json:"cachedAt"`
}

type CandidateSelectorDiagnostics struct {
	defaultSelector *DefaultSelector
}

func NewCandidateSelectorDiagnostics(defaultSelector *DefaultSelector) *CandidateSelectorDiagnostics {
	return &CandidateSelectorDiagnostics{
		defaultSelector: defaultSelector,
	}
}

func (d *CandidateSelectorDiagnostics) ReadAssociationCache() []AssociationCacheEntrySnapshot {
	d.defaultSelector.cacheMu.RLock()
	defer d.defaultSelector.cacheMu.RUnlock()

	keys := lo.Keys(d.defaultSelector.associationCache)
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].CompanyID != keys[j].CompanyID {
			return keys[i].CompanyID < keys[j].CompanyID
		}

		return keys[i].ModelID < keys[j].ModelID
	})

	return lo.Map(keys, func(key associationCacheKey, _ int) AssociationCacheEntrySnapshot {
		entry := d.defaultSelector.associationCache[key]
		if entry == nil {
			return AssociationCacheEntrySnapshot{CompanyID: key.CompanyID, ModelID: key.ModelID}
		}

		return AssociationCacheEntrySnapshot{
			CompanyID:               key.CompanyID,
			ModelID:                 key.ModelID,
			Associations:            append([]*objects.ModelAssociation(nil), entry.associations...),
			CandidateCount:          len(entry.candidates),
			ChannelCount:            entry.channelCount,
			LatestChannelUpdateTime: entry.latestChannelUpdateTime,
			LatestModelUpdateTime:   entry.latestModelUpdateTime,
			ChannelCacheVersion:     entry.channelCacheVersion,
			CachedAt:                entry.cachedAt,
		}
	})
}
