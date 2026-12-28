package model

import "slices"

// Languages lists the explicit choices shared by settings and UI catalogs.
func Languages() []string { return []string{"en", "ru"} }

// Settings are machine-local. The export path excludes local security decisions.
type Settings struct {
	Language           string   `json:"language"`
	Theme              string   `json:"theme"`
	Startup            string   `json:"startup"`
	AutoProfiles       []string `json:"autoProfiles"`
	Launch             bool     `json:"launch"`
	Minimized          bool     `json:"minimized"`
	ConnectOnLaunch    bool     `json:"connectOnLaunch"`
	MultiConnect       bool     `json:"multiConnect"`
	CloseToTray        bool     `json:"closeToTray"`
	ConfirmExit        bool     `json:"confirmExit"`
	DisconnectOnExit   bool     `json:"disconnectOnExit"`
	ConfirmDisconnect  bool     `json:"confirmDisconnect"`
	ConfirmReconnect   bool     `json:"confirmReconnect"`
	ConfirmDelete      bool     `json:"confirmDelete"`
	Notifications      bool     `json:"notifications"`
	HideExternalIP     bool     `json:"hideExternalIP"`
	DisableProxyChecks bool     `json:"disableProxyChecks"`
	PanelCheckSeconds  int      `json:"panelCheckSeconds"`
	StatsCheckSeconds  int      `json:"statsCheckSeconds"`
	Encryption         bool     `json:"encryption"`
	BypassLAN          bool     `json:"bypassLan"`
	OnFailure          string   `json:"onFailure"`
	Global             bool     `json:"global"`
	Rules              Rules    `json:"rules"`
	LogLevel           string   `json:"logLevel"`
	LogLimit           int      `json:"logLimit"`
}

func DefaultSettings() Settings {
	return Settings{
		Language: "auto", Theme: "dark", Startup: "off", AutoProfiles: []string{},
		CloseToTray: true, ConfirmExit: true, ConfirmDelete: true, ConfirmDisconnect: true,
		ConfirmReconnect: true, Notifications: true, LogLevel: "info", LogLimit: 1000,
		OnFailure: "direct", Rules: DefaultRules(), PanelCheckSeconds: 30, StatsCheckSeconds: 5,
	}
}

func ValidFailure(mode string) bool {
	return mode == "direct" || mode == "fallback" || mode == "block"
}

// ValidProfileList checks the shape of an auto-connect or restore list.
// The store or archive resolves its entries against the actual profiles.
func ValidProfileList(ids []string) bool {
	if len(ids) > MaxActive {
		return false
	}
	for i, id := range ids {
		if id == "" || slices.Contains(ids[:i], id) {
			return false
		}
	}
	return true
}

// Valid checks the settings shared by the editor and storage. Routing
// rules and profile references are checked separately against the current data.
func (s Settings) Valid() bool {
	return ValidFailure(s.OnFailure) && ValidProfileList(s.AutoProfiles) &&
		s.PanelCheckSeconds >= 1 && s.PanelCheckSeconds <= 3600 &&
		s.StatsCheckSeconds >= 1 && s.StatsCheckSeconds <= 3600 &&
		(s.Language == "auto" || slices.Contains(Languages(), s.Language)) &&
		slices.Contains([]string{"system", "dark", "light"}, s.Theme) &&
		slices.Contains([]string{"off", "selected", "restore"}, s.Startup) &&
		slices.Contains([]string{"info", "debug", "warning", "error"}, s.LogLevel) &&
		s.LogLimit >= 1 && s.LogLimit <= MaxLogEntries
}

// Release builds set this from the same tag used for resources and packages.
var Version = "0.1.0"

const MaxActive = 5
const MaxLogEntries = 5000
const MaxProfileBytes = 256 << 10
const MaxArchiveBytes = 16 << 20
const MaxProfilesPerImport = 1000

// Link is a passive measurement, not a connectivity check. A missing
// sample is different from zero retransmits or zero estimated loss.
type Link struct {
	TunnelMTU  int      `json:"tunnelMtu,omitempty"`
	TCPMSS     int      `json:"tcpMss,omitempty"`
	UDPPayload int      `json:"udpPayload,omitempty"`
	Quality    string   `json:"quality,omitempty"`
	RTT        *float64 `json:"rttMs,omitempty"`
	RTTAt      int64    `json:"rttAt,omitempty"`
	Loss       *float64 `json:"lossPercent,omitempty"`
	// Units are inbound packets for WG and outbound bytes for TCP.
	LossCount   uint64 `json:"lossCount"`
	SampleCount uint64 `json:"sampleCount,omitempty"`
	RecentCount uint64 `json:"recentCount"`
	RecentTotal uint64 `json:"recentTotal,omitempty"`
	TCPTimeouts uint64 `json:"tcpTimeouts,omitempty"`
	TCPProbes   uint64 `json:"tcpProbes,omitempty"`
}

// LatencySample records an HTTPS check through the proxy. A zero duration
// denotes a failed check, not a zero-latency response.
type LatencySample struct {
	At int64 `json:"at"`
	MS int64 `json:"ms"`
}

// ExternalIP is ephemeral. An empty address means the lookup failed.
type ExternalIP struct {
	Address string `json:"address"`
	Country string `json:"country,omitempty"`
	City    string `json:"city,omitempty"`
}

// Summary intentionally omits the source document, scripts and passwords.
type Summary struct {
	Link
	ID            string          `json:"id"`
	Name          string          `json:"name"`
	Kind          string          `json:"kind"`
	Endpoint      string          `json:"endpoint"`
	ExternalIP    *ExternalIP     `json:"externalIP,omitempty"`
	Latency       []LatencySample `json:"latency,omitempty"`
	SavedEndpoint *string         `json:"savedEndpoint,omitempty"`
	State         string          `json:"state"`
	Active        bool            `json:"active"`
	Error         string          `json:"error,omitempty"`
	Problem       *UserError      `json:"problem,omitempty"`
	Since         int64           `json:"since"`
	Tx            uint64          `json:"tx"`
	Rx            uint64          `json:"rx"`
	TxRate        uint64          `json:"txRate"`
	RxRate        uint64          `json:"rxRate"`
	Local         bool            `json:"local"`
	Global        bool            `json:"global"`
	LiveKind      string          `json:"liveKind,omitempty"`
	Split         bool            `json:"split"`
	Approved      bool            `json:"approved"`
	HasScripts    bool            `json:"hasScripts"`
	Changed       bool            `json:"changed"`
}

type Entry struct {
	ProfileID string `json:"profileId,omitempty"`
	At        int64  `json:"at"`
	Level     string `json:"level"`
	Message   string `json:"message"`
}

type State struct {
	ServiceMismatch bool      `json:"serviceMismatch,omitempty"`
	Revision        string    `json:"revision,omitempty"`
	Online          bool      `json:"online"`
	Version         string    `json:"version"`
	Selected        string    `json:"selected"`
	Profiles        []Summary `json:"profiles"`
	Settings        Settings  `json:"settings"`
	Logs            []Entry   `json:"logs"`
	LogRevision     uint64    `json:"logRevision,omitempty"`
}

// Updates is sent only to a caller that already has the matching State.
// An empty list means no active sessions. A full snapshot has no updates key.
type Updates struct {
	Revision    string    `json:"revision"`
	Updates     []Summary `json:"updates"`
	Logs        []Entry   `json:"logs,omitempty"`
	LogRevision uint64    `json:"logRevision,omitempty"`
}

type ImportFile struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// ImportMessage carries either a localized outcome code or parser diagnostics.
type ImportMessage struct {
	Label string   `json:"label"`
	Args  []string `json:"args,omitempty"`
	Code  string   `json:"code,omitempty"`
	Text  string   `json:"text,omitempty"`
}

type ImportResult struct {
	IDs      []string        `json:"ids"`
	Messages []ImportMessage `json:"messages"`
	Omitted  int             `json:"omitted,omitempty"`
	Restored bool            `json:"restored,omitempty"`
}
