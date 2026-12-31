package embycompat

const (
	// LibraryViewID is the virtual Emby collection that exposes the movie library.
	LibraryViewID = "miyabi-movies"
	userID        = "miyabi-user"

	DefaultUsername = "miyabi"
	serverName      = "Miyabi"
	productName     = "Emby Server"
	serverVersion   = "4.8.0.0"

	ticksPerSecond = 10_000_000
	finishedRatio  = 0.95
	embyDateLayout = "2006-01-02T15:04:05.0000000Z"
)

type Settings struct {
	Enabled     bool   `json:"enabled"`
	Username    string `json:"username"`
	HasPassword bool   `json:"has_password"`
}

type SettingsUpdate struct {
	Enabled  bool
	Username string
	Password string
}

type DeviceInfo struct {
	Client   string
	Device   string
	DeviceID string
	Version  string
	Token    string
}

type User struct {
	Name                  string `json:"Name"`
	ServerId              string `json:"ServerId"`
	Id                    string `json:"Id"`
	HasPassword           bool   `json:"HasPassword"`
	HasConfiguredPassword bool   `json:"HasConfiguredPassword"`
	Enabled               bool   `json:"Enabled"`
}

type SessionInfo struct {
	Id                 string `json:"Id"`
	UserId             string `json:"UserId"`
	UserName           string `json:"UserName"`
	DeviceId           string `json:"DeviceId,omitempty"`
	DeviceName         string `json:"DeviceName,omitempty"`
	Client             string `json:"Client,omitempty"`
	ApplicationVersion string `json:"ApplicationVersion,omitempty"`
	LastActivityDate   string `json:"LastActivityDate,omitempty"`
	IsActive           bool   `json:"IsActive"`
}

type AuthResult struct {
	User        User        `json:"User"`
	SessionInfo SessionInfo `json:"SessionInfo"`
	AccessToken string      `json:"AccessToken"`
	ServerId    string      `json:"ServerId"`
}

type PublicSystemInfo struct {
	LocalAddress           string `json:"LocalAddress,omitempty"`
	ServerName             string `json:"ServerName"`
	Version                string `json:"Version"`
	ProductName            string `json:"ProductName"`
	Id                     string `json:"Id"`
	StartupWizardCompleted bool   `json:"StartupWizardCompleted"`
	HasPendingRestart      bool   `json:"HasPendingRestart"`
	OperatingSystem        string `json:"OperatingSystem,omitempty"`
}

type SystemInfo struct {
	PublicSystemInfo
	WanAddress         string `json:"WanAddress,omitempty"`
	Architecture       string `json:"Architecture,omitempty"`
	EnvironmentVersion string `json:"EnvironmentVersion,omitempty"`
	SupportsHttps      bool   `json:"SupportsHttps"`
}

type NamedItem struct {
	Name string `json:"Name"`
	Id   string `json:"Id,omitempty"`
}

type Person struct {
	Name            string `json:"Name"`
	Id              string `json:"Id,omitempty"`
	Type            string `json:"Type,omitempty"`
	Role            string `json:"Role,omitempty"`
	PrimaryImageTag string `json:"PrimaryImageTag,omitempty"`
}

type UserItemData struct {
	PlaybackPositionTicks int64   `json:"PlaybackPositionTicks"`
	PlayCount             int     `json:"PlayCount"`
	IsFavorite            bool    `json:"IsFavorite"`
	LastPlayedDate        string  `json:"LastPlayedDate,omitempty"`
	Played                bool    `json:"Played"`
	Key                   string  `json:"Key,omitempty"`
	PlayedPercentage      float64 `json:"PlayedPercentage,omitempty"`
}

type Item struct {
	Name              string            `json:"Name"`
	Id                string            `json:"Id"`
	ServerId          string            `json:"ServerId,omitempty"`
	Type              string            `json:"Type"`
	MediaType         string            `json:"MediaType,omitempty"`
	IsFolder          bool              `json:"IsFolder"`
	CollectionType    string            `json:"CollectionType,omitempty"`
	OriginalTitle     string            `json:"OriginalTitle,omitempty"`
	SortName          string            `json:"SortName,omitempty"`
	Overview          string            `json:"Overview,omitempty"`
	PremiereDate      string            `json:"PremiereDate,omitempty"`
	ProductionYear    int               `json:"ProductionYear,omitempty"`
	RunTimeTicks      int64             `json:"RunTimeTicks,omitempty"`
	CommunityRating   float64           `json:"CommunityRating,omitempty"`
	Genres            []string          `json:"Genres,omitempty"`
	People            []Person          `json:"People,omitempty"`
	Studios           []NamedItem       `json:"Studios,omitempty"`
	SeriesName        string            `json:"SeriesName,omitempty"`
	ProviderIds       map[string]string `json:"ProviderIds,omitempty"`
	ImageTags         map[string]string `json:"ImageTags"`
	BackdropImageTags []string          `json:"BackdropImageTags"`
	UserData          UserItemData      `json:"UserData"`
}

type ItemQueryResult struct {
	Items            []Item `json:"Items"`
	TotalRecordCount int    `json:"TotalRecordCount"`
	StartIndex       int    `json:"StartIndex"`
}

type MediaStream struct {
	Type                   string `json:"Type"`
	Index                  int    `json:"Index"`
	Codec                  string `json:"Codec,omitempty"`
	IsExternal             bool   `json:"IsExternal"`
	IsTextSubtitleStream   bool   `json:"IsTextSubtitleStream,omitempty"`
	SupportsExternalStream bool   `json:"SupportsExternalStream,omitempty"`
	Protocol               string `json:"Protocol,omitempty"`
	IsDefault              bool   `json:"IsDefault,omitempty"`
	Default                bool   `json:"Default,omitempty"`
}

type MediaSource struct {
	Id                   string        `json:"Id"`
	Name                 string        `json:"Name"`
	Path                 string        `json:"Path"`
	Protocol             string        `json:"Protocol"`
	Type                 string        `json:"Type"`
	Container            string        `json:"Container,omitempty"`
	RunTimeTicks         int64         `json:"RunTimeTicks,omitempty"`
	IsRemote             bool          `json:"IsRemote"`
	SupportsDirectPlay   bool          `json:"SupportsDirectPlay"`
	SupportsDirectStream bool          `json:"SupportsDirectStream"`
	SupportsTranscoding  bool          `json:"SupportsTranscoding"`
	DirectStreamUrl      string        `json:"DirectStreamUrl,omitempty"`
	MediaStreams         []MediaStream `json:"MediaStreams"`
}

type PlaybackInfo struct {
	MediaSources  []MediaSource `json:"MediaSources"`
	PlaySessionId string        `json:"PlaySessionId"`
}

type ItemsQuery struct {
	SearchTerm       string
	SortBy           string
	SortOrder        string
	StartIndex       int
	Limit            int
	IncludeItemTypes []string
	PersonIDs        []string
	ParentID         string
}
