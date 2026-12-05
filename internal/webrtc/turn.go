package webrtc

import (
	"fmt"
	"net"

	"github.com/pion/logging"
	"github.com/pion/turn/v4"
)

// StartTURN starts an embedded STUN/TURN UDP+TCP server using pion/turn/v4.
func StartTURN(listenAddr, publicIP, realm, username, password string) (*turn.Server, error) {
	udpListener, err := net.ListenPacket("udp4", listenAddr)
	if err != nil {
		return nil, fmt.Errorf("listen turn udp %s: %w", listenAddr, err)
	}
	tcpListener, tcpErr := net.Listen("tcp4", listenAddr)

	if publicIP == "" {
		publicIP = "127.0.0.1"
	}
	parsedIP := net.ParseIP(publicIP)
	if parsedIP == nil {
		parsedIP = net.ParseIP("127.0.0.1")
	}

	key := turn.GenerateAuthKey(username, realm, password)
	relayGen := &turn.RelayAddressGeneratorStatic{
		RelayAddress: parsedIP,
		Address:      "0.0.0.0",
	}

	cfg := turn.ServerConfig{
		Realm:         realm,
		LoggerFactory: logging.NewDefaultLoggerFactory(),
		AuthHandler: func(u string, r string, srcAddr net.Addr) ([]byte, bool) {
			if u == username && r == realm {
				return key, true
			}
			return nil, false
		},
		PacketConnConfigs: []turn.PacketConnConfig{
			{
				PacketConn:            udpListener,
				RelayAddressGenerator: relayGen,
			},
		},
	}
	if tcpErr == nil {
		cfg.ListenerConfigs = []turn.ListenerConfig{
			{
				Listener:              tcpListener,
				RelayAddressGenerator: relayGen,
			},
		}
	}

	srv, err := turn.NewServer(cfg)
	if err != nil {
		_ = udpListener.Close()
		if tcpListener != nil {
			_ = tcpListener.Close()
		}
		return nil, fmt.Errorf("start turn server: %w", err)
	}
	return srv, nil
}
