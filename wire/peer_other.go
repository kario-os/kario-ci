//go:build !linux

package wire

import "errors"

func peerOf(int) (*Peer, error) {
	return nil, errors.New("wire: a peer's credentials are read on Linux alone")
}
