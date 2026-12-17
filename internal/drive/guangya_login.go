package drive

import "time"

const guangyaLoginLifetime = 2 * time.Minute

func newGuangyaProvider(client deviceLoginClient) *storageProvider {
	return newDeviceProvider(client, "光鸭", guangyaLoginLifetime, false)
}
