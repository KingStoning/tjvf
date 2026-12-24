package onboard

import (
	"context"
	"errors"
	"testing"
)

type fakeAPI struct{}

var errReached = errors.New("参数检查已通过")

func (fakeAPI) Do(context.Context, string, string, any, any) error { return errReached }

func TestCreateChecksInterval(t *testing.T) {
	for _, c := range []struct {
		gateway  string
		interval int
		want     error
	}{
		{"", 9, ErrInvalid}, {"", 10, errReached}, {"", 3601, ErrInvalid},
		{"gw-01", minGatewayInterval - 1, ErrInvalid}, {"gw-01", minGatewayInterval, errReached}, {"gw-01", 60, errReached},
	} {
		_, err := Create(context.Background(), fakeAPI{}, "", Device{ID: "a", Kind: KindCollector, Gateway: c.gateway, Interval: c.interval})
		if !errors.Is(err, c.want) {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
