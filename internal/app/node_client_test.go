package app

import (
	"errors"
	"testing"

	"rpgmaker-online/internal/nodeproto"
)

func TestNodeStorageErrIsIdempotent(t *testing.T) {
	notFound := nodeStorageErr(nodeproto.Errorf(nodeproto.CodeNotFound, "missing"))
	if !errors.Is(notFound, errGameFileNotFound) {
		t.Fatalf("not found mapping = %v", notFound)
	}
	if isStorageUnavailable(notFound) {
		t.Fatalf("not found mapped as unavailable: %v", notFound)
	}
	again := nodeStorageErr(notFound)
	if !errors.Is(again, errGameFileNotFound) || isStorageUnavailable(again) {
		t.Fatalf("double mapping = %v (notfound=%v unavailable=%v)", again, errors.Is(again, errGameFileNotFound), isStorageUnavailable(again))
	}
	unavailable := nodeStorageErr(nodeproto.Errorf(nodeproto.CodeUnavailable, "down"))
	if !isStorageUnavailable(unavailable) || !isStorageUnavailable(nodeStorageErr(unavailable)) {
		t.Fatalf("unavailable mapping not preserved: %v", unavailable)
	}
}
