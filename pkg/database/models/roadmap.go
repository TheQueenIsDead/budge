package models

import "github.com/TheQueenIsDead/budge/pkg/database/buckets"

// RoadmapSettings is what the roadmap counts. Accounts are opted
// in one at a time, by Akahu ID, because what counts as the owner's money is
// theirs to say: savings put aside for retirement may be left out on purpose.
type RoadmapSettings struct {
	Accounts []string `json:"accounts"`
	// OneOffs are the memories, by ID, whose spending is left out of the
	// pace, as not expected again: a year of house repairs, a motorbike.
	OneOffs []string `json:"one_offs"`
}

func (rs RoadmapSettings) Key() []byte    { return []byte("roadmap") }
func (rs RoadmapSettings) Bucket() []byte { return buckets.SettingsBucket }
