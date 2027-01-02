package tools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"

	"example.org/auguard/internal/events"
)

type MarkReviewedArgs struct {
	EventID        string `json:"event_id"`
	ResolutionCode string `json:"resolution_code"`
}

func (a MarkReviewedArgs) Digest() ([32]byte, error) {
	if err := (events.Event{ID: a.EventID, Kind: "file"}).Validate(); err != nil {
		return [32]byte{}, err
	}
	switch a.ResolutionCode {
	case "investigated", "false_positive", "follow_up":
	default:
		return [32]byte{}, errors.New("invalid resolution")
	}
	raw, err := json.Marshal(a)
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append([]byte("au_guard/mark_reviewed/v1\n"), raw...)), nil
}
