package ta

import (
	"crypto/ed25519"
	"time"
)

// StandIn is a client of TestClient's stand-in TA, for package ta_test:
// key is its Ed25519 device key, and its statements put in pub and uuid
// (nil and "": that key's and the TA's UUID), and v1's pubP256 (nil: no
// P-256 key).
func StandIn(key ed25519.PrivateKey, pub, pubP256 []byte, uuid string) *Client {
	return newClient(&fakeSession{key: key, pub: pub, pubP256: pubP256, uuid: uuid}, time.Second)
}
