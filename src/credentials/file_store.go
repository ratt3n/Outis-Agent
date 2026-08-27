package credentials

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ratt3n/Outis-Agent/src/domain"
)

type FileStore struct {
	mu      sync.Mutex
	path    string
	records map[string]fileRecord
	latest  map[string]CredentialRef
}

type fileRecord struct {
	Identity   domain.Identity `json:"identity"`
	Credential Credential      `json:"credential"`
	CreatedAt  time.Time       `json:"created_at"`
}

type fileData struct {
	Records map[string]fileRecord    `json:"records"`
	Latest  map[string]CredentialRef `json:"latest,omitempty"`
}

// NewFileStore 打开凭据文件并恢复最近引用；文件缺失时创建空存储，后续 Save 才落盘。
func NewFileStore(path string) (*FileStore, error) {
	if path == "" {
		return nil, fmt.Errorf("credential store path is required")
	}
	store := &FileStore{path: path, records: make(map[string]fileRecord), latest: make(map[string]CredentialRef)}
	if err := store.load(); err != nil {
		return nil, err
	}
	return store, nil
}

// Save 为身份保存账号密码或原始 Cookie，并返回不含秘密的随机引用；写盘失败会回滚内存记录。
func (s *FileStore) Save(identity domain.Identity, credential Credential) (CredentialRef, error) {
	if s == nil {
		return "", fmt.Errorf("credential store is nil")
	}
	if !identity.Valid() {
		return "", fmt.Errorf("invalid identity %q", identity)
	}
	if credential.CookieHeader == "" && (strings.TrimSpace(credential.Username) == "" || strings.TrimSpace(credential.Password) == "") {
		return "", fmt.Errorf("credential must contain a username/password pair or cookie header")
	}
	if strings.ContainsAny(credential.CookieHeader, "\r\n") {
		return "", fmt.Errorf("cookie header must not contain CRLF")
	}

	ref, err := newRef()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[string(ref)] = fileRecord{Identity: identity, Credential: credential, CreatedAt: time.Now().UTC()}
	s.latest[string(identity)] = ref
	if err := s.persistLocked(); err != nil {
		delete(s.records, string(ref))
		return "", err
	}
	return ref, nil
}

// Latest 返回身份最近一次成功保存的凭据引用，不返回凭据内容以保持控制面最小暴露。
func (s *FileStore) Latest(identity domain.Identity) (CredentialRef, bool, error) {
	if s == nil {
		return "", false, fmt.Errorf("credential store is nil")
	}
	if !identity.Valid() {
		return "", false, fmt.Errorf("invalid identity %q", identity)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ref, ok := s.latest[string(identity)]
	if !ok {
		return "", false, nil
	}
	record, exists := s.records[string(ref)]
	if !exists || record.Identity != identity {
		return "", false, nil
	}
	return ref, true, nil
}

// Resolve 按身份和不透明引用读取凭据，拒绝跨身份解析以维护 account_a/account_b 隔离。
func (s *FileStore) Resolve(identity domain.Identity, ref CredentialRef) (Credential, error) {
	if s == nil {
		return Credential{}, fmt.Errorf("credential store is nil")
	}
	if !identity.Valid() {
		return Credential{}, fmt.Errorf("invalid identity %q", identity)
	}
	if ref == "" {
		return Credential{}, fmt.Errorf("credential reference is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, ok := s.records[string(ref)]
	if !ok {
		return Credential{}, fmt.Errorf("credential reference %q not found", ref)
	}
	if record.Identity != identity {
		return Credential{}, fmt.Errorf("credential reference belongs to a different identity")
	}
	return record.Credential, nil
}

// load 读取并校验私有凭据文件；权限不安全或 JSON 损坏时拒绝启动而不是降级运行。
func (s *FileStore) load() error {
	info, statErr := os.Stat(s.path)
	if statErr == nil {
		if info.Mode().Perm()&0o077 != 0 {
			return fmt.Errorf("credential store %q has insecure permissions %o; expected 600", s.path, info.Mode().Perm())
		}
	} else if !os.IsNotExist(statErr) {
		return fmt.Errorf("stat credential store: %w", statErr)
	}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read credential store: %w", err)
	}
	var decoded fileData
	if err := json.Unmarshal(data, &decoded); err != nil {
		return fmt.Errorf("decode credential store: %w", err)
	}
	if decoded.Records != nil {
		s.records = decoded.Records
	}
	if decoded.Latest != nil {
		s.latest = decoded.Latest
	}
	if len(s.latest) == 0 {
		for ref, record := range s.records {
			key := string(record.Identity)
			current, ok := s.latest[key]
			if !ok || record.CreatedAt.After(s.records[string(current)].CreatedAt) {
				s.latest[key] = CredentialRef(ref)
			}
		}
	}
	return nil
}

// persistLocked 在持锁期间以 0600 临时文件原子替换凭据库，避免并发写入产生半文件。
func (s *FileStore) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("create credential store directory: %w", err)
	}
	data, err := json.MarshalIndent(fileData{Records: s.records, Latest: s.latest}, "", "  ")
	if err != nil {
		return fmt.Errorf("encode credential store: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".credentials-*.tmp")
	if err != nil {
		return fmt.Errorf("create credential temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set credential temp file mode: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write credential temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close credential temp file: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("replace credential store: %w", err)
	}
	if err := os.Chmod(s.path, 0o600); err != nil {
		return fmt.Errorf("set credential store mode: %w", err)
	}
	return nil
}

// newRef 生成不可预测的凭据引用；引用可持久化但不包含账号、密码或 Cookie 内容。
func newRef() (CredentialRef, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", fmt.Errorf("generate credential reference: %w", err)
	}
	return CredentialRef(hex.EncodeToString(bytes[:])), nil
}
