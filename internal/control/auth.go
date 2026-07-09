package control

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const maxRequestSkew = 2 * time.Minute

type SignedRequest struct {
	Timestamp int64  `json:"timestamp"`
	Signature string `json:"signature"`
}

func signRegisterRequest(req RegisterRequest, networkKey string) string {
	fields := []string{
		"register",
		req.NetworkName,
		req.NetworkCIDR,
		req.NodeName,
		req.Address,
		req.PublicKey,
		strconv.Itoa(req.ListenPort),
		req.Endpoint,
		strconv.Itoa(req.PersistentKeepaliveSeconds),
		strconv.FormatInt(req.Timestamp, 10),
	}
	for _, candidate := range req.EndpointCandidates {
		fields = append(fields, strings.TrimSpace(candidate.Address), strings.TrimSpace(candidate.Kind))
	}
	return signFields(networkKey, fields...)
}

func signUnregisterRequest(req UnregisterRequest, networkKey string) string {
	return signFields(networkKey,
		"unregister",
		req.NetworkName,
		req.NetworkCIDR,
		req.PublicKey,
		strconv.FormatInt(req.Timestamp, 10),
	)
}

func signICEExchangeRequest(req ICEExchangeRequest, networkKey string) string {
	fields := []string{
		"ice_exchange",
		req.NetworkName,
		req.NetworkCIDR,
		req.PublicKey,
		req.PeerPublicKey,
		req.Ufrag,
		req.Pwd,
		strconv.FormatInt(req.Timestamp, 10),
	}
	for _, candidate := range req.Candidates {
		fields = append(fields, strings.TrimSpace(candidate))
	}
	return signFields(networkKey, fields...)
}

func signClusterRegisterRequest(req ClusterRegisterRequest, networkKey string) string {
	fields := []string{
		"cluster_register",
		req.NetworkName,
		req.NetworkCIDR,
		req.Registration.NetworkID,
		req.Registration.Node.NodeName,
		req.Registration.Node.Address,
		req.Registration.Node.PublicKey,
		req.Registration.Node.Endpoint,
		req.Registration.Node.LastSeenAt.UTC().Format(time.RFC3339Nano),
		req.Registration.ExpiresAt.UTC().Format(time.RFC3339Nano),
		strconv.FormatInt(req.Timestamp, 10),
	}
	for _, candidate := range req.Registration.Node.EndpointCandidates {
		fields = append(fields, strings.TrimSpace(candidate.Address), strings.TrimSpace(candidate.Kind))
	}
	return signFields(networkKey, fields...)
}

func signClusterUnregisterRequest(req ClusterUnregisterRequest, networkKey string) string {
	return signFields(networkKey,
		"cluster_unregister",
		req.NetworkName,
		req.NetworkCIDR,
		req.Tombstone.NetworkID,
		req.Tombstone.PublicKey,
		req.Tombstone.RemovedAt.UTC().Format(time.RFC3339Nano),
		strconv.FormatInt(req.Timestamp, 10),
	)
}

func signClusterSnapshotRequest(req ClusterSnapshotRequest, networkKey string) string {
	return signFields(networkKey,
		"cluster_snapshot",
		req.NetworkName,
		req.NetworkCIDR,
		strconv.FormatInt(req.Timestamp, 10),
	)
}

func signClusterICEOfferRequest(req ClusterICEOfferRequest, networkKey string) string {
	fields := []string{
		"cluster_ice_offer",
		req.NetworkName,
		req.NetworkCIDR,
		req.Offer.NetworkID,
		req.Offer.Offer.PublicKey,
		req.Offer.Offer.PeerPublicKey,
		req.Offer.Offer.Ufrag,
		req.Offer.Offer.Pwd,
		req.Offer.Offer.ExpiresAt.UTC().Format(time.RFC3339Nano),
		strconv.FormatInt(req.Timestamp, 10),
	}
	for _, candidate := range req.Offer.Offer.Candidates {
		fields = append(fields, strings.TrimSpace(candidate))
	}
	return signFields(networkKey, fields...)
}

func signFields(secret string, fields ...string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	for _, field := range fields {
		mac.Write([]byte(field))
		mac.Write([]byte{0})
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func validateTimestamp(ts int64, now time.Time) error {
	if ts == 0 {
		return fmt.Errorf("timestamp is required")
	}
	requestTime := time.Unix(ts, 0)
	diff := now.Sub(requestTime)
	if diff < 0 {
		diff = -diff
	}
	if diff > maxRequestSkew {
		return fmt.Errorf("request timestamp is outside allowed skew")
	}
	return nil
}

func validHexMAC(sig string) bool {
	if len(sig) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(strings.TrimSpace(sig))
	return err == nil
}
