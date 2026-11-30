package models

import "github.com/TheQueenIsDead/budge/pkg/database/buckets"

// DefaultRoadmapGrowthRate is the yearly return assumed until the owner names
// their own: about what a savings account pays.
const DefaultRoadmapGrowthRate = 3.0

// RoadmapSettings is what the roadmap counts and assumes. Accounts are opted
// in one at a time, by Akahu ID, because what counts as the owner's money is
// theirs to say: savings put aside for retirement may be left out on purpose.
type RoadmapSettings struct {
	Accounts []string `json:"accounts"`
	// GrowthRate is the yearly return assumed on the plan, as a percentage.
	GrowthRate float64 `json:"growth_rate"`
}

func (rs RoadmapSettings) Key() []byte    { return []byte("roadmap") }
func (rs RoadmapSettings) Bucket() []byte { return buckets.SettingsBucket }
