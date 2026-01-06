package storage

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/leducphong21/mpc-core/pkg/types"

	"github.com/syndtr/goleveldb/leveldb"
)

// SessionRepository — kho lưu trữ phiên
type SessionRepository struct {
	storage *Storage
}

// NewSessionRepository — tạo kho lưu trữ phiên
func NewSessionRepository(storage *Storage) *SessionRepository {
	return &SessionRepository{storage: storage}
}

// SaveSession — lưu phiên
func (r *SessionRepository) SaveSession(session *types.SessionState) error {
	session.UpdatedAt = time.Now()
	key := PrefixSession + session.ID
	return r.storage.PutJSON(key, session)
}

// GetSession — lấy phiên
func (r *SessionRepository) GetSession(sessionID string) (*types.SessionState, error) {
	key := PrefixSession + sessionID
	var session types.SessionState
	err := r.storage.GetJSON(key, &session)
	if err != nil {
		if err == leveldb.ErrNotFound {
			return nil, fmt.Errorf("session not found: %s", sessionID)
		}
		return nil, err
	}
	return &session, nil
}

// DeleteSession — xóa phiên
func (r *SessionRepository) DeleteSession(sessionID string) error {
	key := PrefixSession + sessionID
	return r.storage.Delete(key)
}

// UpdateSessionStatus — cập nhật trạng thái phiên
func (r *SessionRepository) UpdateSessionStatus(sessionID, status string) error {
	session, err := r.GetSession(sessionID)
	if err != nil {
		return err
	}
	session.Status = status
	return r.SaveSession(session)
}

// UpdateSessionError — cập nhật lỗi phiên
func (r *SessionRepository) UpdateSessionError(sessionID, errMsg string) error {
	session, err := r.GetSession(sessionID)
	if err != nil {
		return err
	}
	session.Status = "failed"
	session.Error = errMsg
	return r.SaveSession(session)
}

// ListActiveSessions — liệt kê tất cả phiên đang hoạt động
func (r *SessionRepository) ListActiveSessions() ([]*types.SessionState, error) {
	data, err := r.storage.GetAllByPrefix(PrefixSession)
	if err != nil {
		return nil, err
	}

	var sessions []*types.SessionState
	for _, v := range data {
		var session types.SessionState
		if err := json.Unmarshal(v, &session); err != nil {
			continue
		}
		if session.Status == "pending" || session.Status == "running" {
			sessions = append(sessions, &session)
		}
	}
	return sessions, nil
}

// ListSessionsByWallet — liệt kê tất cả phiên của một ví
func (r *SessionRepository) ListSessionsByWallet(walletID string) ([]*types.SessionState, error) {
	data, err := r.storage.GetAllByPrefix(PrefixSession)
	if err != nil {
		return nil, err
	}

	var sessions []*types.SessionState
	for _, v := range data {
		var session types.SessionState
		if err := json.Unmarshal(v, &session); err != nil {
			continue
		}
		if session.WalletID == walletID {
			sessions = append(sessions, &session)
		}
	}
	return sessions, nil
}

// CleanupExpiredSessions — dọn dẹp các phiên đã hết hạn
func (r *SessionRepository) CleanupExpiredSessions(maxAge time.Duration) error {
	data, err := r.storage.GetAllByPrefix(PrefixSession)
	if err != nil {
		return err
	}

	batch := r.storage.NewBatch()
	for key, v := range data {
		var session types.SessionState
		if err := json.Unmarshal(v, &session); err != nil {
			continue
		}
		// Dọn dẹp các phiên đã hoàn thành hoặc thất bại và đã quá hạn
		if (session.Status == "completed" || session.Status == "failed") &&
			time.Since(session.UpdatedAt) > maxAge {
			batch.Delete(key)
		}
	}
	return batch.Write()
}
