package gosmo

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"
)

// Azure SQL Database and Fabric SQL Database cannot enter another database
// through USE or cross-database RPC. Keep the Server's identity and lifetime,
// but acquire database-scoped work from a pool that logs in there directly.
//
// Each such pool would otherwise take the caller's MaxOpenConns/MaxIdleConns
// for itself, so browsing N databases kept up to N+1 times the idle sessions
// the caller asked for, against per-database session caps that are small on
// the low service tiers. So a secondary pool keeps at most
// databasePoolMaxIdle idle sessions for at most databasePoolIdleTime, and at
// most maxDatabasePools of them are cached, the least recently used retired
// first. Nothing is pinned to their sessions (a pooled call never leaves its
// session elsewhere, see Database.withConn's section), so a short idle life
// costs only a login on the next use. The login pool keeps the caller's
// settings.
const (
	maxDatabasePools     = 8
	databasePoolMaxIdle  = 2
	databasePoolIdleTime = time.Minute
)

type databasePoolCache struct {
	mu     sync.Mutex
	pools  map[string]*databasePool // by NameKey under the server collation
	tick   uint64                   // advances on every lease, for LRU
	closed bool
}

// databasePool is one cached secondary pool. A pool is retired — taken out
// of the cache — when it is the least recently used one past
// maxDatabasePools, or when its database is dropped, renamed or otherwise
// left (forgetDatabasePool). A retired pool still leased is closed when its
// last lease ends, so a caller between databasePool and pool.Conn, or inside
// withRetry's next attempt, never finds it closed under it.
type databasePool struct {
	db      *sql.DB
	leases  int
	used    uint64
	retired bool
}

// databasePool is the pool a database-scoped call on name acquires from, and
// release, which the caller must call once it no longer acquires from it —
// for a read returning rows, when the rows close. On an instance (or a
// NewServer pool, which cannot be cloned) and for the login database it is
// the Server's own pool.
func (s *Server) databasePool(name string) (_ *sql.DB, release func(), _ error) {
	noop := func() {}
	if s.info == nil || !s.info.IsDatabaseScoped() || s.login == nil {
		return s.db, noop, nil
	}
	var retired *sql.DB
	defer func() { closeRetired(retired) }() // after the Unlock below
	s.databases.mu.Lock()
	defer s.databases.mu.Unlock()
	if s.databases.closed {
		return nil, nil, context.Canceled
	}

	s.login.mu.Lock()
	opts, build := s.login.opts, s.login.build
	s.login.mu.Unlock()
	if SameName(s.info.Collation, opts.Database, name) {
		return s.db, noop, nil
	}
	key := NameKey(s.info.Collation, name)
	p := s.databases.pools[key]
	if p == nil {
		opts.Database = name
		connector, err := build(opts)
		if err != nil {
			return nil, nil, err
		}
		p = &databasePool{db: sql.OpenDB(connector)}
		configurePool(p.db, secondaryPoolOptions(opts))
		if s.databases.pools == nil {
			s.databases.pools = make(map[string]*databasePool)
		}
		if len(s.databases.pools) >= maxDatabasePools {
			retired = s.retireLRULocked()
		}
		s.databases.pools[key] = p
	}
	s.databases.tick++
	p.used = s.databases.tick
	p.leases++
	var once sync.Once
	return p.db, func() { once.Do(func() { s.releaseDatabasePool(p) }) }, nil
}

// secondaryPoolOptions is opts with the idle limits a secondary pool gets
// (see maxDatabasePools); MaxOpenConns and ConnMaxLifetime stay the caller's.
func secondaryPoolOptions(opts ConnectionOptions) ConnectionOptions {
	opts.MaxIdleConns = min(opts.MaxIdleConns, databasePoolMaxIdle)
	if opts.ConnMaxIdleTime <= 0 || opts.ConnMaxIdleTime > databasePoolIdleTime {
		opts.ConnMaxIdleTime = databasePoolIdleTime
	}
	return opts
}

// retireLRULocked retires the least recently leased cached pool, returning
// it when it is to be closed now (see retireLocked). The caller holds
// s.databases.mu.
func (s *Server) retireLRULocked() *sql.DB {
	var lruKey string
	var lru *databasePool
	for key, p := range s.databases.pools {
		if lru == nil || p.used < lru.used {
			lruKey, lru = key, p
		}
	}
	if lru == nil {
		return nil
	}
	return s.retireLocked(lruKey, lru)
}

// retireLocked takes p out of the cache. It returns p's pool when nothing
// leases it, for the caller to close once it has let go of s.databases.mu
// (closing idle sessions is network I/O); otherwise the last lease closes it.
// The caller holds s.databases.mu.
func (s *Server) retireLocked(key string, p *databasePool) *sql.DB {
	delete(s.databases.pools, key)
	p.retired = true
	if p.leases == 0 {
		return p.db
	}
	return nil
}

// closeRetired closes a pool retireLocked handed back, if any.
func closeRetired(db *sql.DB) {
	if db != nil {
		_ = db.Close()
	}
}

func (s *Server) releaseDatabasePool(p *databasePool) {
	s.databases.mu.Lock()
	p.leases--
	done := p.retired && p.leases == 0
	s.databases.mu.Unlock()
	if done {
		_ = p.db.Close()
	}
}

// forgetDatabasePool retires the cached pool for name, after a write that
// leaves it unopenable by that name (see leftLoginDatabase): the next call
// on name opens a pool afresh and reports a dropped database as not found,
// rather than failing at login on a pool to what is gone. Later calls on a
// Database still named that way open a new pool.
func (s *Server) forgetDatabasePool(name string) {
	if s.info == nil || !s.info.IsDatabaseScoped() {
		return
	}
	key := NameKey(s.info.Collation, name)
	var retired *sql.DB
	s.databases.mu.Lock()
	if p := s.databases.pools[key]; p != nil {
		retired = s.retireLocked(key, p)
	}
	s.databases.mu.Unlock()
	closeRetired(retired)
}

func configurePool(pool *sql.DB, opts ConnectionOptions) {
	if opts.MaxOpenConns > 0 {
		pool.SetMaxOpenConns(opts.MaxOpenConns)
	}
	pool.SetMaxIdleConns(opts.MaxIdleConns)
	if opts.ConnMaxLifetime > 0 {
		pool.SetConnMaxLifetime(opts.ConnMaxLifetime)
	}
	pool.SetConnMaxIdleTime(opts.ConnMaxIdleTime)
}

// closeDatabasePools closes every cached pool, leased or not: Close has
// already cancelled the work leasing them (see Server.bound). A pool retired
// earlier and still leased closes when its lease ends, which that same
// cancellation brings soon.
func (s *Server) closeDatabasePools() error {
	s.databases.mu.Lock()
	s.databases.closed = true
	pools := s.databases.pools
	s.databases.pools = nil
	for _, p := range pools {
		p.retired = true
	}
	s.databases.mu.Unlock()
	var err error
	for _, p := range pools {
		err = errors.Join(err, p.db.Close())
	}
	return err
}

// leaseCachedDatabasePools leases every cached secondary pool, for
// ReleaseIdleConnections: one retired meanwhile must not close under it.
func (s *Server) leaseCachedDatabasePools() (_ []*sql.DB, release func()) {
	s.databases.mu.Lock()
	leased := make([]*databasePool, 0, len(s.databases.pools))
	pools := make([]*sql.DB, 0, len(s.databases.pools))
	for _, p := range s.databases.pools {
		p.leases++
		leased = append(leased, p)
		pools = append(pools, p.db)
	}
	s.databases.mu.Unlock()
	return pools, func() {
		for _, p := range leased {
			s.releaseDatabasePool(p)
		}
	}
}
