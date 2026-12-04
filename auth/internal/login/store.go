package login

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"
)

var errInvalidToken = errors.New("invalid token")
var errTokenLimit = errors.New("too many tokens")
var tokenBucket = []byte("lfs-tokens-v1")

type TokenInfo struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}
type tokenRecord struct {
	TokenInfo
	Owner User   `json:"owner"`
	Hash  string `json:"hash"`
}
type tokenStore struct{ db *bolt.DB }

func openTokenStore(path string) (*tokenStore, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, errors.New("cannot create token data directory")
	}
	db, err := bolt.Open(path, 0600, &bolt.Options{Timeout: time.Second})
	if err != nil {
		return nil, errors.New("cannot open token database; verify storage and single-replica ownership")
	}
	// A Kubernetes fsGroup remount may add group permissions to existing files.
	if err = os.Chmod(path, 0600); err != nil {
		_ = db.Close()
		return nil, errors.New("cannot secure token database permissions")
	}
	if err = db.Update(func(tx *bolt.Tx) error { _, err := tx.CreateBucketIfNotExists(tokenBucket); return err }); err != nil {
		db.Close()
		return nil, errors.New("cannot initialize token database")
	}
	return &tokenStore{db: db}, nil
}
func (s *tokenStore) close() error { return s.db.Close() }
func validTokenName(name string) bool {
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 80 {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func (s *tokenStore) create(owner User, name string, days int, now time.Time) (TokenInfo, string, error) {
	name = strings.TrimSpace(name)
	if !validTokenName(name) || (days != 7 && days != 30 && days != 90) {
		return TokenInfo{}, "", errors.New("invalid token name or lifetime")
	}
	id, err := randomToken()
	if err != nil {
		return TokenInfo{}, "", err
	}
	id = id[:32]
	secret, err := randomToken()
	if err != nil {
		return TokenInfo{}, "", err
	}
	raw := "rlfs_" + id + "_" + secret
	digest := sha256.Sum256([]byte(raw))
	info := TokenInfo{ID: id, Name: name, CreatedAt: now.UTC(), ExpiresAt: now.Add(time.Duration(days) * 24 * time.Hour).UTC()}
	record := tokenRecord{TokenInfo: info, Owner: owner, Hash: hex.EncodeToString(digest[:])}
	data, err := json.Marshal(record)
	if err != nil {
		return TokenInfo{}, "", err
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(tokenBucket)
		active, total := 0, 0
		if err := b.ForEach(func(_, v []byte) error {
			var r tokenRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if r.Owner.ID == owner.ID {
				total++
				if r.RevokedAt == nil && now.Before(r.ExpiresAt) {
					active++
				}
			}
			return nil
		}); err != nil {
			return err
		}
		if active >= 100 || total >= 1000 {
			return errTokenLimit
		}
		if b.Get([]byte(id)) != nil {
			return errors.New("token identifier collision")
		}
		return b.Put([]byte(id), data)
	})
	if err != nil {
		return TokenInfo{}, "", err
	}
	return info, raw, nil
}
func (s *tokenStore) list(owner string) ([]TokenInfo, error) {
	result := make([]TokenInfo, 0)
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(tokenBucket).ForEach(func(_, v []byte) error {
			var r tokenRecord
			if err := json.Unmarshal(v, &r); err != nil {
				return err
			}
			if r.Owner.ID == owner {
				result = append(result, r.TokenInfo)
			}
			return nil
		})
	})
	sort.Slice(result, func(i, j int) bool { return result[i].CreatedAt.After(result[j].CreatedAt) })
	return result, err
}
func (s *tokenStore) revoke(owner, id string, now time.Time) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(tokenBucket)
		data := b.Get([]byte(id))
		if data == nil {
			return errInvalidToken
		}
		var r tokenRecord
		if err := json.Unmarshal(data, &r); err != nil {
			return err
		}
		if r.Owner.ID != owner {
			return errInvalidToken
		}
		if r.RevokedAt != nil {
			return nil
		}
		now = now.UTC()
		r.RevokedAt = &now
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		return b.Put([]byte(id), data)
	})
}
func (s *tokenStore) authenticate(raw string, now time.Time) (User, TokenInfo, error) {
	parts := strings.Split(raw, "_")
	if len(parts) != 3 || parts[0] != "rlfs" || len(parts[1]) != 32 || len(parts[2]) != 64 {
		return User{}, TokenInfo{}, errInvalidToken
	}
	if _, err := hex.DecodeString(parts[1] + parts[2]); err != nil {
		return User{}, TokenInfo{}, errInvalidToken
	}
	var record tokenRecord
	err := s.db.View(func(tx *bolt.Tx) error {
		data := tx.Bucket(tokenBucket).Get([]byte(parts[1]))
		if data == nil {
			return errInvalidToken
		}
		return json.Unmarshal(data, &record)
	})
	if err != nil {
		return User{}, TokenInfo{}, err
	}
	digest := sha256.Sum256([]byte(raw))
	expected, err := hex.DecodeString(record.Hash)
	if err != nil || len(expected) != sha256.Size {
		return User{}, TokenInfo{}, errors.New("invalid token database record")
	}
	if subtle.ConstantTimeCompare(digest[:], expected) != 1 || record.RevokedAt != nil || !now.Before(record.ExpiresAt) {
		return User{}, TokenInfo{}, errInvalidToken
	}
	return record.Owner, record.TokenInfo, nil
}
