package auth

// The Jellyfin wire shapes for sign-in (Phase 2d), projected
// from Jellyfin's UserDto / SessionInfoDto /
// AuthenticationResult. Only the fields clients read are
// modelled; Configuration and Policy ride as the empty
// objects Jellyfin's defaults amount to for a single
// full-access user.

// UserDTO is Jellyfin's UserDto, GoFin's one user.
type UserDTO struct {
	Name                  string         `json:"Name"`
	ServerID              string         `json:"ServerId"`
	ServerName            string         `json:"ServerName,omitempty"`
	ID                    string         `json:"Id"`
	HasPassword           bool           `json:"HasPassword"`
	HasConfiguredPassword bool           `json:"HasConfiguredPassword"`
	HasConfiguredEasyPassword bool       `json:"HasConfiguredEasyPassword"`
	EnableAutoLogin       bool           `json:"EnableAutoLogin"`
	Configuration         map[string]any `json:"Configuration"`
	Policy                map[string]any `json:"Policy"`
}

// SessionInfoDTO is the sign-in response's session block:
// who signed in, from what client and device.
type SessionInfoDTO struct {
	ID           string `json:"Id"`
	UserID       string `json:"UserId"`
	UserName     string `json:"UserName"`
	Client       string `json:"Client"`
	DeviceName   string `json:"DeviceName"`
	DeviceID     string `json:"DeviceId"`
	ApplicationVersion string `json:"ApplicationVersion,omitempty"`
	IsActive     bool   `json:"IsActive"`
	SupportsMediaControl bool `json:"SupportsMediaControl"`
}

// AuthenticationResult is POST /Users/AuthenticateByName's
// answer: the user, the session, the token, the server.
type AuthenticationResult struct {
	User        UserDTO        `json:"User"`
	SessionInfo SessionInfoDTO `json:"SessionInfo"`
	AccessToken string         `json:"AccessToken"`
	ServerID    string         `json:"ServerId"`
}

// NewUserDTO builds the one user's DTO. sessionID seeds the
// SessionInfo Id when the DTO is built for an authentication
// result; the caller fills SessionInfo itself.
func NewUserDTO(userName, serverID, serverName string, hasPassword bool) UserDTO {
	return UserDTO{
		Name:                  userName,
		ServerID:              serverID,
		ServerName:            serverName,
		ID:                    UserID(userName),
		HasPassword:           hasPassword,
		HasConfiguredPassword: hasPassword,
		Configuration:         map[string]any{},
		Policy: map[string]any{
			"IsAdministrator":           true,
			"IsDisabled":                false,
			"EnableAllLibraries":        true,
			"EnableMediaPlayback":       true,
			"EnableContentDownloading":  false,
			"EnableRemoteAccess":        true,
		},
	}
}

// PublicUserDTO is the /Users/Public projection: the user
// picker's fields only (no Policy/Configuration detail).
func PublicUserDTO(userName, serverID string, hasPassword bool) map[string]any {
	return map[string]any{
		"Name":                  userName,
		"ServerId":              serverID,
		"Id":                    UserID(userName),
		"HasPassword":           hasPassword,
		"HasConfiguredPassword": hasPassword,
		"HasConfiguredEasyPassword": false,
		"EnableAutoLogin":       false,
	}
}
