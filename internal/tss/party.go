package tss

import (
	"crypto/ecdsa"
	"encoding/hex"
	"fmt"
	"math/big"
	"sort"
	"sync"

	"github.com/bnb-chain/tss-lib/v2/common"
	"github.com/bnb-chain/tss-lib/v2/ecdsa/keygen"
	"github.com/bnb-chain/tss-lib/v2/ecdsa/signing"
	"github.com/bnb-chain/tss-lib/v2/tss"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/sirupsen/logrus"
)

// LocalParty — thành phần tham gia cục bộ
type LocalParty struct {
	PartyID   *tss.PartyID
	Params    *tss.Parameters
	LocalData *keygen.LocalPartySaveData
	Key       *big.Int
	Index     int
}

// PartyIDGenerator — trình sinh ID thành viên
type PartyIDGenerator struct {
	mu      sync.Mutex
	counter int
}

var partyIDGen = &PartyIDGenerator{}

// GeneratePartyID — tạo PartyID cho node
func GeneratePartyID(nodeID string, index int) *tss.PartyID {
	// Sử dụng hash của nodeID làm key
	keyBytes := crypto.Keccak256([]byte(nodeID))
	key := new(big.Int).SetBytes(keyBytes)

	return tss.NewPartyID(nodeID, nodeID, key)
}

// CreatePartyIDs — tạo danh sách PartyID từ danh sách nodeID
func CreatePartyIDs(nodeIDs []string) tss.SortedPartyIDs {
	var partyIDs []*tss.PartyID

	for i, nodeID := range nodeIDs {
		pid := GeneratePartyID(nodeID, i)
		partyIDs = append(partyIDs, pid)
	}

	// Sắp xếp theo key
	sortedIDs := tss.SortPartyIDs(partyIDs)
	return sortedIDs
}

// GetPartyIndex — lấy chỉ số của party trong danh sách đã sắp xếp
func GetPartyIndex(sortedPartyIDs tss.SortedPartyIDs, nodeID string) int {
	for i, pid := range sortedPartyIDs {
		if pid.Id == nodeID {
			return i
		}
	}
	return -1
}

// CreateKeygenParams — tạo tham số cho keygen
// threshold: số node tối thiểu cần để ký (góc nhìn người dùng)
// Thư viện TSS sử dụng threshold t, trong đó t+1 = threshold người dùng
func CreateKeygenParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold, total int) *tss.Parameters {
	// Đảm bảo partyID có trong danh sách
	var ourPartyID *tss.PartyID
	for _, pid := range partyIDs {
		if pid.Id == partyID.Id {
			ourPartyID = pid
			break
		}
	}

	if ourPartyID == nil {
		logrus.Error("Our party ID not found in party list")
		return nil
	}

	ctx := tss.NewPeerContext(partyIDs)
	// Người dùng cung cấp threshold; TSS cần threshold-1
	tssThreshold := threshold - 1
	params := tss.NewParameters(tss.S256(), ctx, ourPartyID, len(partyIDs), tssThreshold)

	return params
}

// CreateSigningParams — tạo tham số cho signing
// threshold: số node tối thiểu cần để ký (góc nhìn người dùng)
// Thư viện TSS sử dụng threshold t, trong đó t+1 = threshold người dùng
func CreateSigningParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold int) *tss.Parameters {
	var ourPartyID *tss.PartyID
	for _, pid := range partyIDs {
		if pid.Id == partyID.Id {
			ourPartyID = pid
			break
		}
	}

	if ourPartyID == nil {
		logrus.Error("Our party ID not found in party list")
		return nil
	}

	ctx := tss.NewPeerContext(partyIDs)
	// Người dùng cung cấp threshold; TSS cần threshold-1
	tssThreshold := threshold - 1
	params := tss.NewParameters(tss.S256(), ctx, ourPartyID, len(partyIDs), tssThreshold)

	return params
}

// PublicKeyToAddress — lấy địa chỉ Ethereum từ public key
func PublicKeyToAddress(pubKey *ecdsa.PublicKey) string {
	return crypto.PubkeyToAddress(*pubKey).Hex()
}

// PublicKeyToHex — chuyển public key sang hex
func PublicKeyToHex(pubKey *ecdsa.PublicKey) string {
	pubKeyBytes := crypto.FromECDSAPub(pubKey)
	return hex.EncodeToString(pubKeyBytes)
}

// GetPublicKeyFromLocalData — lấy public key từ localData
func GetPublicKeyFromLocalData(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, error) {
	pkX, pkY := localData.ECDSAPub.X(), localData.ECDSAPub.Y()

	pubKey := &ecdsa.PublicKey{
		Curve: tss.S256(),
		X:     pkX,
		Y:     pkY,
	}

	return pubKey, nil
}

// RecoverPublicKey — khôi phục public key và địa chỉ từ localData
func RecoverPublicKey(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, string, error) {
	pubKey, err := GetPublicKeyFromLocalData(localData)
	if err != nil {
		return nil, "", err
	}

	address := PublicKeyToAddress(pubKey)
	return pubKey, address, nil
}

// MessageWrapper — bọc message để gửi qua P2P
type MessageWrapper struct {
	From        string `json:"from"`
	To          string `json:"to"`
	IsBroadcast bool   `json:"is_broadcast"`
	Data        []byte `json:"data"`
	Round       int    `json:"round"`
}

// SerializeMessage — tuần tự hóa (serialize) TSS message
func SerializeMessage(msg tss.Message) (*MessageWrapper, error) {
	data, routing, err := msg.WireBytes()
	if err != nil {
		return nil, fmt.Errorf("failed to get wire bytes: %w", err)
	}

	wrapper := &MessageWrapper{
		From:        msg.GetFrom().Id,
		IsBroadcast: routing.IsBroadcast,
		Data:        data,
	}

	if !routing.IsBroadcast && len(routing.To) > 0 {
		wrapper.To = routing.To[0].Id
	}

	return wrapper, nil
}

// DeserializeMessage — giải tuần tự (deserialize) TSS message
func DeserializeMessage(wrapper *MessageWrapper, partyIDs tss.SortedPartyIDs) (tss.ParsedMessage, error) {
	// Tìm PartyID của người gửi
	var fromPartyID *tss.PartyID
	for _, pid := range partyIDs {
		if pid.Id == wrapper.From {
			fromPartyID = pid
			break
		}
	}

	if fromPartyID == nil {
		return nil, fmt.Errorf("sender party not found: %s", wrapper.From)
	}

	// Phân tích/parse message
	msg, err := tss.ParseWireMessage(wrapper.Data, fromPartyID, wrapper.IsBroadcast)
	if err != nil {
		return nil, fmt.Errorf("failed to parse wire message: %w", err)
	}

	return msg, nil
}

// SignatureData — dữ liệu chữ ký
type SignatureData struct {
	R *big.Int
	S *big.Int
	V int
}

// GetSignature — lấy SignatureData từ common.SignatureData
func GetSignature(signData *common.SignatureData) *SignatureData {
	return &SignatureData{
		R: new(big.Int).SetBytes(signData.R),
		S: new(big.Int).SetBytes(signData.S),
		V: int(signData.SignatureRecovery[0]),
	}
}

// SignatureToBytes — chuyển signature thành bytes (r||s||v)
func SignatureToBytes(sig *SignatureData) []byte {
	rBytes := sig.R.Bytes()
	sBytes := sig.S.Bytes()

	// Đảm bảo r và s đều 32 bytes
	r := make([]byte, 32)
	s := make([]byte, 32)
	copy(r[32-len(rBytes):], rBytes)
	copy(s[32-len(sBytes):], sBytes)

	// Kết hợp: r || s || v
	signature := make([]byte, 65)
	copy(signature[:32], r)
	copy(signature[32:64], s)
	signature[64] = byte(sig.V)

	return signature
}

// SignatureToHex — chuyển signature sang hex
func SignatureToHex(sig *SignatureData) string {
	return hex.EncodeToString(SignatureToBytes(sig))
}

// PrepareKeysForSigning — chuẩn bị localData cho việc ký
func PrepareKeysForSigning(localData *keygen.LocalPartySaveData, signerIDs []string) (*keygen.LocalPartySaveData, error) {
	// Sắp xếp signerIDs
	sortedSignerIDs := make([]string, len(signerIDs))
	copy(sortedSignerIDs, signerIDs)
	sort.Strings(sortedSignerIDs)

	// Tạo bản localData mới dùng cho signing
	newLocalData := *localData

	return &newLocalData, nil
}

// GetOriginalIndex — lấy chỉ số gốc trong localData
func GetOriginalIndex(localData *keygen.LocalPartySaveData, nodeID string) (int, error) {
	for i, id := range localData.Ks {
		if id.String() == nodeID || id.Cmp(crypto.Keccak256Hash([]byte(nodeID)).Big()) == 0 {
			return i, nil
		}
	}
	return -1, fmt.Errorf("party not found in key data")
}

// BuildSigningPartyIDs — xây dựng PartyIDs cho signing từ signerNodeIDs
func BuildSigningPartyIDs(localData *keygen.LocalPartySaveData, signerNodeIDs []string) (tss.SortedPartyIDs, error) {
	partyIDs := CreatePartyIDs(signerNodeIDs)
	return partyIDs, nil
}

// NewKeygenParty — tạo party cho keygen
func NewKeygenParty(params *tss.Parameters, outChan chan tss.Message, endChan chan *keygen.LocalPartySaveData) *keygen.LocalParty {
	return keygen.NewLocalParty(params, outChan, endChan).(*keygen.LocalParty)
}

// NewSigningParty — tạo party cho signing
func NewSigningParty(msg *big.Int, params *tss.Parameters, key *keygen.LocalPartySaveData, outChan chan tss.Message, endChan chan *common.SignatureData) *signing.LocalParty {
	return signing.NewLocalParty(msg, params, *key, outChan, endChan).(*signing.LocalParty)
}
