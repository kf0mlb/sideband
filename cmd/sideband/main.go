package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"flag"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"sideband/internal/config"
	"sideband/internal/media"
	"sideband/internal/sip"
	"sideband/internal/store"
	"sideband/internal/web"
	"sideband/internal/webrtc"
)

func main() {
	cfgPath := flag.String("config", "sideband.toml", "Path to TOML config file (auto-created if missing)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if cfg.ExternalIP == "" && cfg.STUNServer != "" {
		if pubIP, stunErr := config.DiscoverPublicIP(cfg.STUNServer); stunErr != nil {
			log.Printf("stun: discovery via %s failed (%v)", cfg.STUNServer, stunErr)
		} else {
			cfg.ExternalIP = pubIP
			log.Printf("stun: discovered public IP %s", pubIP)
		}
	}

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.Close()

	pool := media.NewPortPool(cfg.RTPPortMin, cfg.RTPPortMax)

	var iceURLs []string
	if cfg.TURNAddr != "" {
		turnSrv, err := webrtc.StartTURN(cfg.TURNAddr, cfg.ExternalIP, cfg.TURNRealm, cfg.TURNUser, cfg.TURNPass)
		if err != nil {
			log.Printf("turn: disabled (%v)", err)
		} else {
			defer turnSrv.Close()
			host := cfg.ExternalIP
			if host == "" {
				host = "127.0.0.1"
			}
			iceURLs = append(iceURLs, "stun:"+host+cfg.TURNAddr, "turn:"+host+cfg.TURNAddr)
			log.Printf("turn: listening UDP on %s", cfg.TURNAddr)
		}
	}

	hub := webrtc.NewHub(st, pool, iceURLs, cfg.TURNUser, cfg.TURNPass)

	sipSrv, err := sip.NewServer(cfg, st, pool, hub)
	if err != nil {
		log.Fatalf("init sip server: %v", err)
	}
	hub.SetRouter(sipSrv)

	webSrv, err := web.NewServer(*cfgPath, cfg, st, sipSrv, hub)
	if err != nil {
		log.Fatalf("init web server: %v", err)
	}

	var acmeMgr *autocert.Manager
	var localCert *tls.Certificate
	if cfg.ACMEDomain != "" {
		acmeMgr = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(cfg.ACMEDomain),
			Cache:      autocert.DirCache(cfg.ACMECacheDir),
			Email:      cfg.ACMEEmail,
		}
		localCert = generateLocalhostCert()

		sipTLS := acmeMgr.TLSConfig()
		sipTLS.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if hello.ServerName == "" {
				h := *hello
				h.ServerName = cfg.ACMEDomain
				return acmeMgr.GetCertificate(&h)
			}
			if strings.EqualFold(hello.ServerName, cfg.ACMEDomain) {
				return acmeMgr.GetCertificate(hello)
			}
			if localCert != nil {
				return localCert, nil
			}
			return acmeMgr.GetCertificate(hello)
		}
		sipSrv.SetTLSConfig(sipTLS)

		go func() {
			log.Printf("acme: listening HTTP-01 challenge on :80 for %s", cfg.ACMEDomain)
			_ = http.ListenAndServe(":80", acmeMgr.HTTPHandler(nil))
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           webSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	if acmeMgr != nil {
		baseTLS := acmeMgr.TLSConfig()
		baseTLS.GetCertificate = func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			if strings.EqualFold(hello.ServerName, cfg.ACMEDomain) {
				return acmeMgr.GetCertificate(hello)
			}
			if localCert != nil {
				return localCert, nil
			}
			return acmeMgr.GetCertificate(hello)
		}
		httpServer.TLSConfig = baseTLS
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		if acmeMgr != nil {
			log.Printf("web: HTTPS Admin Console at https://%s%s", cfg.ACMEDomain, cfg.HTTPAddr)
			if err := httpServer.ListenAndServeTLS("", ""); err != nil && err != http.ErrServerClosed {
				log.Fatalf("https server: %v", err)
			}
		} else {
			log.Printf("web: Admin Console at http://localhost%s  |  Softphone at http://localhost%s/phone", cfg.HTTPAddr, cfg.HTTPAddr)
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("http server: %v", err)
			}
		}
	}()

	go func() {
		if err := sipSrv.ListenAndServe(ctx); err != nil {
			log.Fatalf("sip server: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("sideband: shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func generateLocalhostCert() *tls.Certificate {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil
	}
	tmpl := x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil
	}
	return &tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
}
