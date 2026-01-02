package p2p

import (
	"context"
	"sync"
	"time"

	dht "github.com/libp2p/go-libp2p-kad-dht"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/discovery/mdns"
	drouting "github.com/libp2p/go-libp2p/p2p/discovery/routing"
	dutil "github.com/libp2p/go-libp2p/p2p/discovery/util"
	"github.com/sirupsen/logrus"
)

const (
	// Namespace của dịch vụ discovery
	DiscoveryNamespace = "mpc-wallet"
	// Tên dịch vụ mDNS
	MDNSServiceTag = "_mpc-wallet._tcp"
	// Khoảng thời gian cho discovery
	DiscoveryInterval = time.Second * 30
)

// Discovery - dịch vụ phát hiện nút
type Discovery struct {
	host   host.Host
	ctx    context.Context
	cancel context.CancelFunc

	// Phát hiện bằng DHT
	dht         *dht.IpfsDHT
	routingDisc *drouting.RoutingDiscovery

	// Phát hiện bằng mDNS
	mdnsService mdns.Service

	// Các nút được phát hiện
	foundPeers map[peer.ID]peer.AddrInfo
	peersMu    sync.RWMutex

	// Thông báo phát hiện nút
	peerChan chan peer.AddrInfo

	// Cấu hình
	enableDHT  bool
	enableMDNS bool

	log *logrus.Entry
}

// DiscoveryConfig cấu hình dịch vụ phát hiện
type DiscoveryConfig struct {
	EnableDHT      bool
	EnableMDNS     bool
	BootstrapPeers []peer.AddrInfo
	Namespace      string
}

// NewDiscovery tạo dịch vụ phát hiện
func NewDiscovery(ctx context.Context, h host.Host, cfg *DiscoveryConfig) (*Discovery, error) {
	ctx, cancel := context.WithCancel(ctx)

	d := &Discovery{
		host:       h,
		ctx:        ctx,
		cancel:     cancel,
		foundPeers: make(map[peer.ID]peer.AddrInfo),
		peerChan:   make(chan peer.AddrInfo, 100),
		enableDHT:  cfg.EnableDHT,
		enableMDNS: cfg.EnableMDNS,
		log:        logrus.WithField("component", "discovery"),
	}

	// Khởi tạo DHT
	if cfg.EnableDHT {
		if err := d.initDHT(ctx, cfg.BootstrapPeers); err != nil {
			cancel()
			return nil, err
		}
	}

	// Khởi tạo mDNS (phát hiện mạng cục bộ)
	if cfg.EnableMDNS {
		if err := d.initMDNS(); err != nil {
			d.log.WithError(err).Warn("Failed to initialize mDNS, continuing without it")
		}
	}

	return d, nil
}

// initDHT Khởi tạo Kademlia DHT
func (d *Discovery) initDHT(ctx context.Context, bootstrapPeers []peer.AddrInfo) error {
	d.log.Info("Initializing DHT...")

	// Tạo DHT
	kademliaDHT, err := dht.New(ctx, d.host,
		dht.Mode(dht.ModeAutoServer),
		dht.ProtocolPrefix("/mpc-wallet"),
	)
	if err != nil {
		return err
	}
	d.dht = kademliaDHT

	// Khởi động DHT
	if err := kademliaDHT.Bootstrap(ctx); err != nil {
		return err
	}

	// Kết nối tới các bootstrap peer
	var wg sync.WaitGroup
	for _, peerInfo := range bootstrapPeers {
		wg.Add(1)
		go func(pi peer.AddrInfo) {
			defer wg.Done()
			if err := d.host.Connect(ctx, pi); err != nil {
				d.log.WithError(err).WithField("peer", pi.ID).Warn("Failed to connect to bootstrap peer")
			} else {
				d.log.WithField("peer", pi.ID).Info("Connected to bootstrap peer")
			}
		}(peerInfo)
	}
	wg.Wait()

	// Tạo routing discovery
	d.routingDisc = drouting.NewRoutingDiscovery(kademliaDHT)

	d.log.Info("DHT initialized")
	return nil
}

// initMDNS Khởi tạo phát hiện mDNS (mạng cục bộ)
func (d *Discovery) initMDNS() error {
	d.log.Info("Initializing mDNS...")

	// Tạo dịch vụ mDNS
	service := mdns.NewMdnsService(d.host, MDNSServiceTag, d)
	if err := service.Start(); err != nil {
		return err
	}
	d.mdnsService = service

	d.log.Info("mDNS initialized")
	return nil
}

// HandlePeerFound implement mdns.Notifee interface - callback khi mDNS phát hiện peer
func (d *Discovery) HandlePeerFound(pi peer.AddrInfo) {
	if pi.ID == d.host.ID() {
		return // Bỏ qua chính nó
	}

	d.log.WithFields(logrus.Fields{
		"peer":  pi.ID.String(),
		"addrs": pi.Addrs,
	}).Info("mDNS discovered peer")

	d.addPeer(pi)
}

// Start Khởi động dịch vụ phát hiện
func (d *Discovery) Start() error {
	// Khởi động vòng lặp phát hiện DHT
	if d.enableDHT && d.routingDisc != nil {
		go d.dhtDiscoveryLoop()
	}

	d.log.Info("Discovery service started")
	return nil
}

// Stop Dừng dịch vụ phát hiện
func (d *Discovery) Stop() error {
	d.cancel()

	if d.mdnsService != nil {
		if err := d.mdnsService.Close(); err != nil {
			d.log.WithError(err).Warn("Failed to close mDNS service")
		}
	}

	if d.dht != nil {
		if err := d.dht.Close(); err != nil {
			d.log.WithError(err).Warn("Failed to close DHT")
		}
	}

	close(d.peerChan)

	d.log.Info("Discovery service stopped")
	return nil
}

// dhtDiscoveryLoop Vòng lặp phát hiện DHT
func (d *Discovery) dhtDiscoveryLoop() {
	// Quảng bá bản thân lên DHT
	dutil.Advertise(d.ctx, d.routingDisc, DiscoveryNamespace)
	d.log.Info("Advertising in DHT namespace: " + DiscoveryNamespace)

	ticker := time.NewTicker(DiscoveryInterval)
	defer ticker.Stop()

	// Thực hiện discovery ngay lập tức một lần
	d.discoverPeers()

	for {
		select {
		case <-d.ctx.Done():
			return
		case <-ticker.C:
			d.discoverPeers()
		}
	}
}

// discoverPeers Tìm các nút mới
func (d *Discovery) discoverPeers() {
	d.log.Debug("Searching for peers...")

	peerChan, err := d.routingDisc.FindPeers(d.ctx, DiscoveryNamespace)
	if err != nil {
		d.log.WithError(err).Warn("Failed to find peers")
		return
	}

	for peer := range peerChan {
		if peer.ID == d.host.ID() {
			continue // Bỏ qua chính nó
		}

		if len(peer.Addrs) == 0 {
			continue // Bỏ qua nút không có địa chỉ
		}

		d.addPeer(peer)
	}
}

// addPeer Thêm nút được phát hiện
func (d *Discovery) addPeer(pi peer.AddrInfo) {
	d.peersMu.Lock()
	_, exists := d.foundPeers[pi.ID]
	d.foundPeers[pi.ID] = pi
	d.peersMu.Unlock()

	if !exists {
		d.log.WithField("peer", pi.ID.String()).Info("New peer discovered")

		// Thử kết nối
		go func() {
			if err := d.host.Connect(d.ctx, pi); err != nil {
				d.log.WithError(err).WithField("peer", pi.ID).Debug("Failed to connect to discovered peer")
			} else {
				d.log.WithField("peer", pi.ID).Info("Connected to discovered peer")
			}
		}()

		// Thông báo
		select {
		case d.peerChan <- pi:
		default:
		}
	}
}

// GetDiscoveredPeers Lấy các nút đã phát hiện
func (d *Discovery) GetDiscoveredPeers() []peer.AddrInfo {
	d.peersMu.RLock()
	defer d.peersMu.RUnlock()

	peers := make([]peer.AddrInfo, 0, len(d.foundPeers))
	for _, pi := range d.foundPeers {
		peers = append(peers, pi)
	}
	return peers
}

// PeerChan Lấy kênh thông báo phát hiện
func (d *Discovery) PeerChan() <-chan peer.AddrInfo {
	return d.peerChan
}

// GetDHT Lấy instance DHT
func (d *Discovery) GetDHT() *dht.IpfsDHT {
	return d.dht
}

// FindPeer Tìm nút theo ID
func (d *Discovery) FindPeer(peerID peer.ID) (peer.AddrInfo, error) {
	if d.dht == nil {
		d.peersMu.RLock()
		pi, ok := d.foundPeers[peerID]
		d.peersMu.RUnlock()
		if ok {
			return pi, nil
		}
		return peer.AddrInfo{}, nil
	}

	return d.dht.FindPeer(d.ctx, peerID)
}
