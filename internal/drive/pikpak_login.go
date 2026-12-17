package drive

import "time"

const pikpakLoginLifetime = 5 * time.Minute

func newPikPakProvider(client deviceLoginClient) *storageProvider {
	return newDeviceProvider(client, "PikPak", pikpakLoginLifetime, true)
}
