package config

import (
	"fmt"
	"net"
	"time"

	"github.com/pion/stun/v3"
)

// DiscoverPublicIP queries a STUN server (e.g. "stun.l.google.com:19302") to
// determine the host's public NAT-mapped IPv4 address.
func DiscoverPublicIP(stunServer string) (string, error) {
	c, err := stun.Dial("udp4", stunServer)
	if err != nil {
		return "", fmt.Errorf("stun dial %s: %w", stunServer, err)
	}
	defer c.Close()

	var mappedIP string
	var stunErr error
	message := stun.MustBuild(stun.TransactionID, stun.BindingRequest)
	done := make(chan struct{})

	if err := c.Start(message, func(res stun.Event) {
		defer close(done)
		if res.Error != nil {
			stunErr = res.Error
			return
		}
		var xorAddr stun.XORMappedAddress
		if err := xorAddr.GetFrom(res.Message); err != nil {
			stunErr = err
			return
		}
		if ip4 := xorAddr.IP.To4(); ip4 != nil {
			mappedIP = ip4.String()
		} else {
			mappedIP = xorAddr.IP.String()
		}
	}); err != nil {
		return "", err
	}

	select {
	case <-done:
		if stunErr != nil {
			return "", stunErr
		}
		if mappedIP == "" {
			return "", fmt.Errorf("stun returned empty address")
		}
		if net.ParseIP(mappedIP) == nil {
			return "", fmt.Errorf("invalid stun ip %q", mappedIP)
		}
		return mappedIP, nil
	case <-time.After(3 * time.Second):
		return "", fmt.Errorf("stun request timed out")
	}
}
