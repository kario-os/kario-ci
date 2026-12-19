package ta

import (
	"crypto/ed25519"
	"time"
)

// StandIn is a client of TestClient's stand-in TA, for package ta_test:
// key is its Ed25519 device key, and its statements put in pub and uuid
// (nil and "": that key's and the TA's UUID).
func StandIn(key ed25519.PrivateKey, pub []byte, uuid string) *Client {
	return newClient(&fakeSession{key: key, pub: pub, uuid: uuid}, time.Second)
}
