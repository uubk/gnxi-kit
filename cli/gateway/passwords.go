package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/uubk/gnxi-kit/v2/cli/conf"
	"github.com/uubk/gnxi-kit/v2/cli/gnmi"
	"github.com/uubk/gnxi-kit/v2/store"
)

const redacted = "redacted"

// passwordMembers are the members of a target that the secrets hold.
var passwordMembers = []string{"password", "enable-password", memberPrivateKey}

const memberPrivateKey = "private-key"

type passwords map[string]string

func passwordKey(member, name string) string {
	return member + "." + name
}

func (doc *targetsDoc) readPasswords(ctx context.Context, s store.Store) error {
	doc.passwords = passwords{}
	if s == nil {
		return nil
	}
	var names []string
	for _, members := range doc.targets {
		for _, m := range members {
			if m.name != flagName {
				continue
			}
			var name string
			if err := json.Unmarshal(m.value, &name); err != nil {
				return fmt.Errorf("target name: %w", err)
			}
			if err := checkName(name); err != nil {
				return err
			}
			names = append(names, name)
		}
	}
	for _, name := range names {
		for _, member := range passwordMembers {
			key := passwordKey(member, name)
			value, err := store.Secret(ctx, s, key)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			doc.passwords[key] = value
		}
	}
	return nil
}

// passwordStore resolves candidates before any part of a Set is persisted.
type passwordStore struct {
	store.Store
	values passwords
}

func (s passwordStore) Load(_ context.Context, key string) ([]byte, error) {
	v, ok := s.values[key]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(v), nil
}

func (p passwords) bind(o *Options, s store.Store) {
	selected := passwords{}
	for i, dst := range []*string{&o.Reach.Target.Password, &o.Reach.EnablePassword, &o.Reach.Target.PrivateKey} {
		key := passwordKey(passwordMembers[i], o.Name)
		if value, ok := p[key]; ok {
			*dst = key
			selected[key] = value
		}
	}
	o.Reach.Secrets = passwordStore{Store: s, values: selected}
}

func (p passwords) changed(old passwords) (changed, removed map[string][]byte) {
	changed, removed = map[string][]byte{}, map[string][]byte{}
	for k, v := range p {
		if old[k] != v {
			changed[k] = []byte(v)
		}
	}
	for k := range old {
		if _, ok := p[k]; !ok {
			removed[k] = nil
		}
	}
	return changed, removed
}

func isPasswordKeyFlag(name string) bool {
	member, ok := strings.CutSuffix(name, "-secret")
	return ok && isPassword(member)
}

func isPassword(name string) bool { return slices.Contains(passwordMembers, name) }

type switchPasswords struct {
	login, enable string
	challenge     bool
	// keyOnly confirms with a login by the private key alone, as the
	// desired configuration refuses passwords.
	keyOnly bool
}

type confirmPasswords struct{}

func (f *fleet) preparePasswords(ctx context.Context, o Options, d dialer, before, desired conf.Tree) (context.Context, func() error, func(), error) {
	if _, managed := o.Reach.Secrets.(passwordStore); !managed {
		return ctx, nil, nil, nil
	}
	p := *d.passwords.Load()
	user := o.Reach.Target.User
	var changed map[string][]byte
	for i, v := range []struct {
		old, next string
		dest      *string
	}{
		{o.Kind.LoginPassword(before, user), o.Kind.LoginPassword(desired, user), &p.login},
		{o.Kind.EnablePassword(before), o.Kind.EnablePassword(desired), &p.enable},
	} {
		if v.old == v.next || v.next == "" {
			continue
		}
		if conf.Key.Encrypted(v.next) {
			return ctx, nil, nil, status.Errorf(codes.InvalidArgument, "rotating %s requires its clear value for a fresh login", passwordMembers[i])
		}
		if clear, ok := o.Kind.ClearPassword(v.next); ok {
			if changed == nil {
				changed = map[string][]byte{}
			}
			changed[passwordKey(passwordMembers[i], o.Name)] = []byte(clear)
			*v.dest = clear
			p.challenge = p.challenge || v.dest == &p.enable
		}
	}
	// A change that leaves the switch refusing passwords is confirmed with
	// the key alone, so that one that locks the gateway out is not kept.
	p.keyOnly = o.Kind.PasswordLogin != nil && !o.Kind.PasswordLogin(desired)
	if changed == nil {
		if p.keyOnly && o.Kind.PasswordLogin(before) {
			return context.WithValue(ctx, confirmPasswords{}, &p), func() error { return nil }, func() {}, nil
		}
		return ctx, nil, nil, nil
	}
	// Gateway Set holds changing before it waits for the device turn. This
	// Set already has the turn, so it can only try to take changing.
	if !f.changing.TryLock() {
		return ctx, nil, nil, status.Error(codes.Aborted, "the gateway is changing targets; retry the password change")
	}
	if f.stopped {
		f.changing.Unlock()
		return ctx, nil, nil, errStopping
	}
	doc := f.doc
	doc.passwords = maps.Clone(doc.passwords)
	for k, v := range changed {
		doc.passwords[k] = string(v)
	}
	tree, err := doc.tree()
	if err != nil {
		f.changing.Unlock()
		return ctx, nil, nil, status.Errorf(codes.Internal, "cannot reflect the new passwords in the gateway model: %v", err)
	}
	commit := func() error {
		if err := f.process.at.Secrets.Save(ctx, changed); err != nil {
			return fmt.Errorf("writing device passwords: %w", err)
		}
		active := p
		active.challenge, active.keyOnly = false, false
		d.passwords.Store(&active)
		f.doc = doc
		for _, t := range f.targets {
			if t.name == o.Name {
				doc.passwords.bind(&t.o, f.process.at.Secrets)
				break
			}
		}
		f.mu.Lock()
		f.own = &gnmi.Snapshot{Tree: tree, Time: time.Now()}
		close(f.changed)
		f.changed = make(chan struct{})
		f.mu.Unlock()
		return nil
	}
	return context.WithValue(ctx, confirmPasswords{}, &p), commit, f.changing.Unlock, nil
}
