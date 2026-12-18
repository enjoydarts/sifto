package service

import (
	"context"

	"github.com/inngest/inngestgo"
)

// JevUpgradeShadowEventData carries the immutable production input and the
// exact reference outcome for a bounded model comparison.
type JevUpgradeShadowEventData struct {
	SampleID       string        `json:"sample_id"`
	UserID         string        `json:"user_id"`
	ItemID         string        `json:"item_id"`
	Kind           string        `json:"kind"`
	LogicalTrigger string        `json:"logical_trigger"`
	Attempt        int           `json:"attempt"`
	MaterialHash   string        `json:"material_hash"`
	Title          string        `json:"title"`
	Content        string        `json:"content,omitempty"`
	Facts          []string      `json:"facts"`
	Summary        string        `json:"summary,omitempty"`
	Policy         JevGatePolicy `json:"policy"`
}

func NewJevUpgradeShadowEvent(data JevUpgradeShadowEventData) inngestgo.GenericEvent[JevUpgradeShadowEventData] {
	data.Facts = append([]string(nil), data.Facts...)
	id := "jev-upgrade-shadow-" + data.SampleID
	return inngestgo.GenericEvent[JevUpgradeShadowEventData]{Name: "item/jev-upgrade-shadow.requested", ID: &id, Data: data}
}

func (p *EventPublisher) SendJevUpgradeShadowE(ctx context.Context, data JevUpgradeShadowEventData) error {
	_, err := p.client.Send(ctx, NewJevUpgradeShadowEvent(data))
	return err
}
