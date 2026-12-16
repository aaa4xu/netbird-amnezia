package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/netbirdio/netbird/route"
	"golang.org/x/sys/unix"
)

type child struct {
	cmd           *exec.Cmd
	data, control *net.UnixConn
	in            *json.Decoder
	out           *json.Encoder
	mu            sync.Mutex
	done          chan struct{}
}

func spawn(ctx context.Context, spec workerSpec) (*child, netip.Prefix, error) {
	empty := netip.Prefix{}
	binary, err := os.Executable()
	if err != nil {
		return nil, empty, err
	}
	cmd := exec.CommandContext(ctx, binary, "worker")
	cmd.Stderr = os.Stderr
	// In particular, do not propagate an admin credential or host forwarding
	// and firewall overrides into a worker.
	cmd.Env = []string{"NB_USE_NETSTACK_MODE=true", "NB_NETSTACK_SKIP_PROXY=true", "PATH=/usr/bin:/bin", "HOME=" + filepath.Dir(spec.SelectionFile)}
	packets, peerPackets, err := socketPair(unix.SOCK_SEQPACKET)
	if err != nil {
		return nil, empty, err
	}
	defer peerPackets.Close()
	data, err := asUnix(packets)
	if err != nil {
		return nil, empty, err
	}
	success := false
	defer func() {
		if !success {
			data.Close()
		}
	}()
	ctrl, peerCtrl, err := socketPair(unix.SOCK_STREAM)
	if err != nil {
		return nil, empty, err
	}
	defer peerCtrl.Close()
	control, err := asUnix(ctrl)
	if err != nil {
		return nil, empty, err
	}
	defer func() {
		if !success {
			control.Close()
		}
	}()
	cmd.ExtraFiles = []*os.File{peerPackets, peerCtrl}
	if err = cmd.Start(); err != nil {
		return nil, empty, err
	}
	peerPackets.Close()
	peerCtrl.Close()
	p := &child{cmd: cmd, control: control, data: data, in: json.NewDecoder(control), out: json.NewEncoder(control), done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		_ = data.Close()
		close(p.done)
	}()
	reply, err := p.call(spec, 75*time.Second)
	if err != nil || !reply.Address.IsValid() || spec.Expected.IsValid() && reply.Address != spec.Expected {
		p.stop()
		if err == nil {
			err = errors.New("invalid address from worker")
		}
		return nil, empty, err
	}
	success = true
	return p, reply.Address, nil
}

func (p *child) call(q any, timeout time.Duration) (status, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var reply workerReply
	if err := p.control.SetDeadline(time.Now().Add(timeout)); err != nil {
		return status{}, err
	}
	if err := p.out.Encode(q); err != nil {
		return status{}, err
	}
	if err := p.in.Decode(&reply); err != nil {
		// Discard the stream after an incomplete response. The supervisor
		// reconnects with the persisted identity.
		_ = p.control.Close()
		return status{}, err
	}
	if reply.Error != "" {
		return status{}, errors.New(reply.Error)
	}
	return reply.Status, nil
}

func (p *child) stop() {
	p.control.Close()
	p.data.Close()
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = p.cmd.Process.Kill()
		<-p.done
	}
}

type instance struct {
	ctx     context.Context
	cancel  context.CancelFunc
	done    chan struct{}
	mu      sync.Mutex
	process *child
}

func (i *instance) query(selection route.NetID) (status, error) {
	i.mu.Lock()
	p := i.process
	i.mu.Unlock()
	if p == nil {
		return status{}, errors.New("worker reconnecting")
	}
	return p.call(workerCommand{Select: selection}, 5*time.Second)
}

func (g *gateway) spec(r registration) workerSpec {
	return workerSpec{
		Name: r.Name, Key: r.key, Auth: r.auth, Expected: r.Prefix,
		ManagementURL: g.config.ManagementURL, Services: g.config.Services,
		SelectionFile: filepath.Join(g.config.StateDir, r.Name+".exit"),
	}
}

func (g *gateway) supervise(r registration, initial *child) *instance {
	ctx, cancel := context.WithCancel(g.ctx)
	inst := &instance{ctx: ctx, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(inst.done)
		device := &binding{key: r.Public}
		defer g.listener.detach(r.Prefix.Addr(), device)
		delay := time.Second
		p := initial
		for {
			if p == nil {
				var err error
				p, _, err = spawn(ctx, g.spec(r))
				if err != nil && ctx.Err() == nil {
					log.Printf("%s: worker startup: %v", r.Name, err)
				}
			}
			if p != nil {
				started := time.Now()
				if err := inst.relay(g.listener, r.Prefix.Addr(), device, p); err != nil && ctx.Err() == nil {
					log.Printf("%s: worker disconnected: %v", r.Name, err)
				}
				p.stop()
				p = nil
				if time.Since(started) > 30*time.Second {
					delay = time.Second
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			delay = min(delay*2, 30*time.Second)
		}
	}()
	return inst
}

func (i *instance) relay(g *ingress, ip netip.Addr, device *binding, p *child) error {
	if err := i.ctx.Err(); err != nil {
		return err
	}
	if err := g.attach(ip, device); err != nil {
		return fmt.Errorf("attach: %w", err)
	}
	device.link.Store(p.data)
	defer device.link.Store(nil)
	i.mu.Lock()
	i.process = p
	i.mu.Unlock()
	defer func() { i.mu.Lock(); i.process = nil; i.mu.Unlock() }()
	stop := context.AfterFunc(i.ctx, func() { _ = p.data.Close() })
	defer stop()
	return readPackets(p.data, func(b []byte) { g.toPhone(ip, p.data, b) })
}

func (i *instance) stop() {
	i.cancel()
	<-i.done
}
