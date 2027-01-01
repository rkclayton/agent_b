// Package brokerclient is the one import another repository uses to speak to the
// broker. It re-exports internal/broker's DeviceClient, including RegisterPush
// and RegisterPushFID, the agent client's public surface and the payload types the
// phone's core builds; everything else stays internal.
package brokerclient

import (
	"harness/internal/broker"
)

const GeneratedImageCapability = broker.GeneratedImageCapability

type (
	GeneratedImage        = broker.GeneratedImage
	GeneratedImages       = broker.GeneratedImages
	GeneratedImageRequest = broker.GeneratedImageRequest
	Client                = broker.Client
	CiphertextFrame       = broker.CiphertextFrame
	Counters              = broker.Counters
	DeviceClient          = broker.DeviceClient
	DeviceDelivery        = broker.DeviceDelivery
	Dialer                = broker.Dialer
	ErrorPayload          = broker.ErrorPayload
	Frame                 = broker.Frame
	Identity              = broker.Identity
	IDOnlyFrame           = broker.IDOnlyFrame
	Pairing               = broker.Pairing
	PairingOffer          = broker.PairingOffer
	PairPeerPayload       = broker.PairPeerPayload
	PushPayload           = broker.PushPayload
	PushApproval          = broker.PushApproval
	Problem               = broker.Problem
	Session               = broker.Session
	SessionFrame          = broker.SessionFrame
	Transport             = broker.Transport
)

// CloseReason supplies the fixed link.session word when the phone cancels a
// connection attempt with context.WithCancelCause, for example on suspension.
var CloseReason = broker.CloseReason

// DirectHello is the unit a device sends upstream to say it can take a direct
// route (docs/direct-transport-v1.md § 3); DeviceClient.EnableDirect sends it
// itself on each relay session (item 34d).
var DirectHello = broker.DirectHello

// DefaultSTUN is the STUN service on the broker's host (§ 5): the address a
// device passes to DeviceClient.EnableDirect.
const DefaultSTUN = "broker.agentb.app:3478"

const (
	DefaultURL    = broker.DefaultURL // the one broker address (item 2wv)
	SendFrameRate = broker.SendFrameRate

	// the three route words DeviceClient.Route returns (item 3ct)
	RouteLAN    = broker.RouteLAN
	RouteDirect = broker.RouteDirect
	RouteRelay  = broker.RouteRelay
	// DeviceClient.OnLANBlocked also sends an empty string when the block clears.
	LANBlockedFirewall      = broker.LANBlockedFirewall
	LANBlockedPublicNetwork = broker.LANBlockedPublicNetwork

	DirectionAgentToDevice = broker.DirectionAgentToDevice
	DirectionDeviceToAgent = broker.DirectionDeviceToAgent

	FrameHello          = broker.FrameHello
	FrameChallenge      = broker.FrameChallenge
	FrameAuth           = broker.FrameAuth
	FrameReady          = broker.FrameReady
	FramePairBegin      = broker.FramePairBegin
	FramePairWaiting    = broker.FramePairWaiting
	FramePairPeer       = broker.FramePairPeer
	FramePairConfirm    = broker.FramePairConfirm
	FramePairComplete   = broker.FramePairComplete
	FramePairProof      = broker.FramePairProof
	FramePushRegister   = broker.FramePushRegister
	FrameSessionInit    = broker.FrameSessionInit
	FrameSessionResp    = broker.FrameSessionResp
	FrameSessionFinish  = broker.FrameSessionFinish
	FrameSessionReady   = broker.FrameSessionReady
	FrameCiphertext     = broker.FrameCiphertext
	FrameAck            = broker.FrameAck
	FrameQueued         = broker.FrameQueued
	FrameResend         = broker.FrameResend
	FrameExpired        = broker.FrameExpired
	FrameResendDeclined = broker.FrameResendDeclined
	FramePing           = broker.FramePing
	FramePong           = broker.FramePong
	FrameError          = broker.FrameError
)

var (
	NewDeviceClient = broker.NewDeviceClient
	OpenPush        = broker.OpenPush
	PushKinds       = broker.PushKinds
	NewClient       = broker.NewClient
	Dial            = broker.Dial
	BeginPairing    = broker.BeginTicketedPairing // the agent's half, with a ticket (item 3da)
	NewPairingCode  = broker.NewPairingCode
	PairingLink     = broker.PairingLink
	ReadPairingLink = broker.ReadPairingLink
	Fingerprint     = broker.Fingerprint
	KeyIDFor        = broker.KeyIDFor
	TranscriptHash  = broker.TranscriptHash
	SignAuth        = broker.SignAuth
	NewResponder    = broker.NewResponder
	SessionPrologue = broker.SessionPrologue
	TransportAAD    = broker.TransportAAD
	Encode          = broker.Encode
	Decode          = broker.Decode
	DecodeInto      = broker.DecodeInto
)

// Item 3ct: the server's pairing ticket and plan token, and the two errors a phone shows
// as they are. DeviceClient.SetLAN and SetPlanToken take what these return.
var (
	FetchPlanToken   = broker.FetchPlanToken
	FetchPlan        = broker.FetchPlan
	ReadPlanToken    = broker.ReadPlanToken
	FetchPairTicket  = broker.FetchPairTicket
	CheckPairTicket  = broker.CheckPairTicket
	ErrPlanExpired   = broker.ErrPlanExpired
	ErrRelayNeedsPro = broker.ErrRelayNeedsPro
)

// Item 3da: the ticket service DeviceClient.SetPairTickets and BeginPairing ask, the pairing
// DeviceClient.OnReplaced names, and the two reasons that are this client's own.
type (
	TicketService   = broker.TicketService
	PairTickets     = broker.PairTickets
	ReplacedPairing = broker.ReplacedPairing
	PlanAnswer      = broker.PlanAnswer
)

const (
	TicketMissing   = broker.TicketMissing
	TicketInvalid   = broker.TicketInvalid
	PairingReplaced = broker.PairingReplaced
)

// ServerTicketKey is the server's public key for both.
const ServerTicketKey = broker.ServerTicketKey
