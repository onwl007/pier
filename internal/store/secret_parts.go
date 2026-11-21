package store

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"uuid"

	"github.com/egoist/mygo"
)

// Named credentials use a fresh reference on every write. For a large
// private key the reference also records the byte length, so a retired
// reference can clean up every part even after a partial write.
func credentialRef(size int) string {
	id := uuid.New().String()
	if size <= mygo.MaxSecretSize {
		return "credential:" + id
	}
	return fmt.Sprintf("credential-parts:%d:%s", size, id)
}

type credentialKeychain struct{ Secrets }

func credentialSize(ref string) (int, error) {
	suffix, ok := strings.CutPrefix(ref, "credential-parts:")
	if !ok {
		return 0, nil
	}
	length, _, ok := strings.Cut(suffix, ":")
	size, err := strconv.Atoi(length)
	if !ok || err != nil || size <= mygo.MaxSecretSize || size > maxBackupSize {
		return 0, errors.New("invalid multipart credential length")
	}
	return size, nil
}

func partRef(ref string, offset int) string {
	return ref + ":" + strconv.Itoa(offset/mygo.MaxSecretSize)
}

func (s credentialKeychain) Set(ref string, value []byte) error {
	size, err := credentialSize(ref)
	if err != nil {
		return err
	}
	if size == 0 {
		return s.Secrets.Set(ref, value)
	}
	if len(value) != size {
		return errors.New("credential length changed")
	}
	for start := 0; start < size; start += mygo.MaxSecretSize {
		if err := s.Secrets.Set(partRef(ref, start), value[start:min(start+mygo.MaxSecretSize, size)]); err != nil {
			return err
		}
	}
	return nil
}

func (s credentialKeychain) Get(ref string) ([]byte, error) {
	size, err := credentialSize(ref)
	if err != nil {
		return nil, err
	}
	if size == 0 {
		return s.Secrets.Get(ref)
	}
	var value []byte
	for start := 0; start < size; start += mygo.MaxSecretSize {
		chunk, err := s.Secrets.Get(partRef(ref, start))
		if err != nil {
			return nil, err
		}
		if len(chunk) != min(mygo.MaxSecretSize, size-start) {
			return nil, errors.New("incomplete keychain credential")
		}
		value = append(value, chunk...)
	}
	return value, nil
}

func (s credentialKeychain) Delete(ref string) error {
	size, err := credentialSize(ref)
	if err != nil {
		return err
	}
	if size == 0 {
		return s.Secrets.Delete(ref)
	}
	for start := 0; start < size; start += mygo.MaxSecretSize {
		if err := s.Secrets.Delete(partRef(ref, start)); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return err
		}
	}
	return nil
}
