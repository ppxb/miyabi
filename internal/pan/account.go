package pan

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type Account struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Avatar string       `json:"avatar"`
	Level  string       `json:"level"`
	Space  AccountSpace `json:"space"`
}

type AccountSpace struct {
	Total     SpaceAmount `json:"total"`
	Used      SpaceAmount `json:"used"`
	Remaining SpaceAmount `json:"remaining"`
}

type SpaceAmount struct {
	Bytes     int64  `json:"bytes"`
	Formatted string `json:"formatted"`
}

// NewAccountSpace converts provider byte counts to display values. Used space
// can exceed the quota when a subscription expires.
func NewAccountSpace(total, used int64) AccountSpace {
	total, used = max(total, 0), max(used, 0)
	amount := func(n int64) SpaceAmount { return SpaceAmount{Bytes: n, Formatted: FormatBytes(n)} }
	return AccountSpace{Total: amount(total), Used: amount(used), Remaining: amount(max(total-used, 0))}
}

// FormatBytes renders a byte count with binary units for space displays.
func FormatBytes(bytes int64) string {
	if bytes <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB", "PB"}
	value := float64(bytes)
	index := 0
	for value >= 1024 && index < len(units)-1 {
		value /= 1024
		index++
	}
	if index == 0 {
		return fmt.Sprintf("%d %s", bytes, units[index])
	}
	return fmt.Sprintf("%.1f %s", value, units[index])
}

type wireSpaceAmount struct {
	Size      json.Number `json:"size"`
	Formatted string      `json:"size_format"`
}

func (value wireSpaceAmount) amount() (SpaceAmount, error) {
	size, err := value.Size.Int64()
	if err != nil {
		return SpaceAmount{}, err
	}
	return SpaceAmount{Bytes: size, Formatted: value.Formatted}, nil
}

func (client *Client) Account(ctx context.Context, accessToken string) (Account, error) {
	type accountWire struct {
		apiResponse
		Data struct {
			ID     json.Number `json:"user_id"`
			Name   string      `json:"user_name"`
			Avatar string      `json:"user_face_m"`
			VIP    struct {
				Level string `json:"level_name"`
			} `json:"vip_info"`
			Space struct {
				Total     wireSpaceAmount `json:"all_total"`
				Used      wireSpaceAmount `json:"all_use"`
				Remaining wireSpaceAmount `json:"all_remain"`
			} `json:"rt_space_info"`
		} `json:"data"`
	}
	result, err := apiRequest[accountWire](
		client,
		client.http.R().SetContext(ctx).SetAuthToken(accessToken),
		http.MethodGet,
		apiURL+"/open/user/info",
		"account",
	)
	if err != nil {
		return Account{}, err
	}
	if result.Data.ID == "" {
		return Account{}, fmt.Errorf("115 account response is missing user_id")
	}
	total, err := result.Data.Space.Total.amount()
	if err != nil {
		return Account{}, fmt.Errorf("decode 115 total space: %w", err)
	}
	used, err := result.Data.Space.Used.amount()
	if err != nil {
		return Account{}, fmt.Errorf("decode 115 used space: %w", err)
	}
	remaining, err := result.Data.Space.Remaining.amount()
	if err != nil {
		return Account{}, fmt.Errorf("decode 115 remaining space: %w", err)
	}
	return Account{
		ID: result.Data.ID.String(), Name: result.Data.Name,
		Avatar: result.Data.Avatar, Level: result.Data.VIP.Level,
		Space: AccountSpace{Total: total, Used: used, Remaining: remaining},
	}, nil
}
