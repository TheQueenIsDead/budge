package models

import "github.com/TheQueenIsDead/budge/pkg/database/buckets"

// RoadmapSettings is what the roadmap counts. Accounts are opted
// in one at a time, by Akahu ID, because what counts as the owner's money is
// theirs to say: savings put aside for retirement may be left out on purpose.
type RoadmapSettings struct {
	Accounts []string `json:"accounts"`
	// KeptKinds are the kinds of memory, by key, whose spending stays in the
	// pace, such as a trip taken every year. Every other memory's is left
	// out, as not expected again: a year of house repairs, a motorbike.
	KeptKinds []string `json:"kept_kinds"`
}

func (rs RoadmapSettings) Key() []byte    { return []byte("roadmap") }
func (rs RoadmapSettings) Bucket() []byte { return buckets.SettingsBucket }
