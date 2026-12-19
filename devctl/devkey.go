package devctl

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The developer account (27-usb-typec.md §4.2): an SSH session on the
// cable logs in as User, an account without a password or a privileged
// group whose home is the developer directory, with a key the user
// allowed on the phone. The Shell takes its requests as its own user's.
const (
	User = "dev"
	UID  = 2000
)

// KeyPath is where a computer on the trusted cable offers its SSH key: an
// HTTP POST of its authorized_keys line to the phone's address, without
// the sharing password (phone-usbshared). In developer mode the phone
// shows the key's fingerprint and asks whether the computer may log in as
// User; 200 is yes, and anything else says why not.
const KeyPath = "/.kario/devkey"

// KeyType is the one kind of key the phone takes from a computer.
const KeyType = "ssh-ed25519"

// MaxKeyLine bounds an offered line; MaxKeyComment its comment, which
// names the computer in Settings.
const (
	MaxKeyLine    = 512
	MaxKeyComment = 64
)

// Key is a computer's public key: its SSH wire form and its comment.
type Key struct {
	Blob    []byte
	Comment string
}

// ParseKey reads an authorized_keys line "ssh-ed25519 BASE64 [COMMENT]":
// no options, an Ed25519 key and nothing else, a comment of text on one
// line. What is written back is Line, never what came in.
func ParseKey(line string) (Key, error) {
	line = strings.TrimSpace(line)
	if len(line) > MaxKeyLine {
		return Key{}, fmt.Errorf("a key line longer than %d bytes", MaxKeyLine)
	}
	typ, rest, _ := strings.Cut(line, " ")
	if typ != KeyType {
		return Key{}, fmt.Errorf("not an %s key: only %s keys log in", KeyType, KeyType)
	}
	b64, comment, _ := strings.Cut(strings.TrimLeft(rest, " "), " ")
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || !ed25519Blob(blob) {
		return Key{}, errors.New("not an Ed25519 public key")
	}
	comment = strings.TrimSpace(comment)
	if len(comment) > MaxKeyComment || !utf8.ValidString(comment) || strings.ContainsFunc(comment, unicode.IsControl) {
		return Key{}, fmt.Errorf("a key's comment is text of at most %d bytes", MaxKeyComment)
	}
	return Key{Blob: blob, Comment: comment}, nil
}

func ed25519Blob(b []byte) bool {
	head := binary.BigEndian.AppendUint32(nil, uint32(len(KeyType)))
	head = binary.BigEndian.AppendUint32(append(head, KeyType...), ed25519.PublicKeySize)
	return len(b) == len(head)+ed25519.PublicKeySize && bytes.HasPrefix(b, head)
}

// KeyOf is the SSH form of an Ed25519 public key.
func KeyOf(pub ed25519.PublicKey, comment string) Key {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(KeyType)))
	b = binary.BigEndian.AppendUint32(append(b, KeyType...), uint32(len(pub)))
	return Key{Blob: append(b, pub...), Comment: comment}
}

// Line is the key's authorized_keys line.
func (k Key) Line() string {
	s := KeyType + " " + base64.StdEncoding.EncodeToString(k.Blob)
	if k.Comment != "" {
		s += " " + k.Comment
	}
	return s
}

// Fingerprint is what the phone shows and the computer prints, as
// ssh-keygen -l prints it.
func (k Key) Fingerprint() string {
	sum := sha256.Sum256(k.Blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// Same: the same key, whatever its comment.
func (k Key) Same(o Key) bool { return bytes.Equal(k.Blob, o.Blob) }
