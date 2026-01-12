# Tài liệu: party.go

Tài liệu này mô tả nội dung và hành vi của `internal/tss/party.go` (helper functions và wrappers cho TSS flows). Nội dung bằng tiếng Việt, format tương tự `KEYGEN.md`: tổng quan, các struct/chức năng chính, mô tả hàm (inputs/outputs/side-effects), các edge case và gợi ý cải tiến.

## Mục lục
- Tổng quan
- Các struct/khái niệm chính
- Danh sách hàm và mô tả chi tiết (inputs/outputs/side-effects)
- Edge cases & lưu ý
- Gợi ý cải tiến
- Tóm tắt nhanh (cheat-sheet)

## Tổng quan
`party.go` chứa các helper functions dùng chung cho cả keygen và signing flows: tạo PartyID từ nodeID, xây dựng `tss.Parameters`, serialize/deserialize message wire bytes cho `tss-lib`, xử lý public key từ `LocalPartySaveData`, và vài tiện ích cho signature (chuyển đổi R/S/V). File cũng cung cấp các constructor wrapper (`NewKeygenParty`, `NewSigningParty`) để tách trực tiếp dependency với `tss-lib` trong code khác.

Mục tiêu của file:
- Chuẩn hoá mapping giữa domain của ứng dụng (nodeID, wallet) và đối tượng TSS (PartyID, Parameters, ParsedMessage).
- Cung cấp các hàm tiện ích để giảm sự trùng lặp trong các session (keygen/resharing/signing).

## Các struct / khái niệm chính
- `LocalParty` — struct nội bộ mô tả dữ liệu local của một party (PartyID, Parameters, LocalPartySaveData, Key, Index) — dùng làm container khi cần giữ dữ liệu local tạm.
- `PartyIDGenerator` — (hiện chỉ khai báo) cho mục đích mở rộng nếu cần sinh PartyID tuần tự.
- `MessageWrapper` — định dạng JSON gửi qua P2P: chứa From/To/IsBroadcast/Data(Raw wire bytes)/Round.
- `SignatureData` — struct chứa R, S (big.Int) và V (recovery) cho chữ ký.

## Danh sách hàm và mô tả chi tiết

- `GeneratePartyID(nodeID string, index int) *tss.PartyID`
  - Mục đích: Sinh `tss.PartyID` từ `nodeID` (sử dụng keccak hash làm key nội bộ).
  - Inputs: `nodeID` (chuỗi), `index` (chỉ số, hiện không dùng cho hashing nhưng giữ làm tham số mở rộng).
  - Outputs: `*tss.PartyID` (Id = nodeID, key = keccak(nodeID)).
  - Side effects: không có, thuần tạo giá trị.
  - Lưu ý: PartyID.Id là `nodeID`, nên tìm kiếm/so sánh PartyID thường bằng `Id`.

- `CreatePartyIDs(nodeIDs []string) tss.SortedPartyIDs`
  - Mục đích: Chuyển danh sách `nodeIDs` thành `tss.SortedPartyIDs` (bắt buộc cho `tss-lib`).
  - Inputs: slice các nodeID.
  - Outputs: `tss.SortedPartyIDs` đã sắp xếp theo key.
  - Side effects: gọi `GeneratePartyID` cho từng node và `tss.SortPartyIDs`.
  - Lưu ý: Sắp xếp là cần thiết vì `tss-lib` dựa trên thứ tự này để map parties.

- `GetPartyIndex(sortedPartyIDs tss.SortedPartyIDs, nodeID string) int`
  - Mục đích: Trả index của party có `Id == nodeID` trong mảng đã sắp xếp.
  - Inputs: danh sách party đã sắp xếp, nodeID.
  - Outputs: index >=0 nếu tìm thấy, -1 nếu không.

- `CreateKeygenParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold, total int) *tss.Parameters`
  - Mục đích: Tạo `tss.Parameters` dùng cho keygen.
  - Inputs:
    - `partyIDs`: danh sách party đã sắp xếp,
    - `partyID`: PartyID của node cục bộ (ourPartyID),
    - `threshold`: ngưỡng người dùng (một giá trị "human-friendly"),
    - `total`: tổng số party.
  - Outputs: `*tss.Parameters` hoặc `nil` nếu `ourPartyID` không có trong `partyIDs`.
  - Side effects: Gọi `tss.NewPeerContext` và `tss.NewParameters` với `tssThreshold = threshold - 1` (chú ý mapping threshold).
  - Lỗi thường gặp: trả `nil` nếu không tìm thấy ourPartyID -> caller cần xử lý.

- `CreateSigningParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold int) *tss.Parameters`
  - Mục đích: Tương tự `CreateKeygenParams` nhưng dành cho signing flows.
  - Lưu ý: cùng quy tắc chuyển `threshold - 1` cho `tss-lib`.

- `PublicKeyToAddress(pubKey *ecdsa.PublicKey) string` và `PublicKeyToHex(pubKey *ecdsa.PublicKey) string`
  - Mục đích: Chuyển public key ECDSA sang địa chỉ Ethereum (Hex) và chuỗi hex (raw pubkey bytes).
  - Inputs: `*ecdsa.PublicKey`.
  - Outputs: chuỗi.
  - Side effects: không có.

- `GetPublicKeyFromLocalData(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, error)`
  - Mục đích: Lấy public key ECDSA từ `LocalPartySaveData` (tss LocalParty save data contains ECDSAPub).
  - Inputs: `LocalPartySaveData` từ `tss-lib`.
  - Outputs: `*ecdsa.PublicKey`, error.
  - Side effects: không có; chuyển X/Y sang `ecdsa.PublicKey`.

- `RecoverPublicKey(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, string, error)`
  - Mục đích: Wrapper để trả cả public key và address (Ethereum hex string).
  - Inputs: `LocalPartySaveData`.
  - Outputs: `(pubKey, address, error)`.

- `MessageWrapper` struct
  - Mục đích: Định nghĩa định dạng JSON gửi qua P2P để bọc wire bytes của `tss.Message`.
  - Fields: From, To, IsBroadcast, Data, Round.
  - Lưu ý: `To` được dùng cho point-to-point; để trống nếu broadcast.

- `SerializeMessage(msg tss.Message) (*MessageWrapper, error)`
  - Mục đích: Lấy wire bytes từ `tss.Message` (msg.WireBytes()) và build `MessageWrapper` với metadata (From, IsBroadcast, To).
  - Inputs: `tss.Message`.
  - Outputs: `*MessageWrapper` hoặc error.
  - Side effects: đọc routing info từ `msg.WireBytes()`.
  - Lưu ý: Caller thường JSON-marshal wrapper rồi gửi qua P2P.

- `DeserializeMessage(wrapper *MessageWrapper, partyIDs tss.SortedPartyIDs) (tss.ParsedMessage, error)`
  - Mục đích: Dựa vào `wrapper.From` tìm `fromPartyID` trong `partyIDs` rồi gọi `tss.ParseWireMessage` để nhận `tss.ParsedMessage`.
  - Inputs: wrapper, danh sách partyIDs.
  - Outputs: `tss.ParsedMessage` hoặc error nếu không tìm sender hoặc parse thất bại.
  - Side effects: không có.

- `SignatureData` struct + `GetSignature(signData *common.SignatureData) *SignatureData`
  - Mục đích: Chuyển `common.SignatureData` (byte slices) của tss-lib thành struct với `big.Int` R/S và V int.
  - Inputs: `*common.SignatureData`.
  - Outputs: `*SignatureData`.
  - Side effects: none.

- `SignatureToBytes(sig *SignatureData) []byte` và `SignatureToHex(sig *SignatureData) string`
  - Mục đích: Chuyển signature thành 65-byte format (r||s||v) và hex string tương ứng.
  - Inputs: `*SignatureData`.
  - Outputs: byte slice (65 bytes) hoặc hex string.
  - Side effects: đảm bảo r và s được padded lên 32 bytes mỗi cái.
  - Lưu ý: V được viết ở byte thứ 64.

- `PrepareKeysForSigning(localData *keygen.LocalPartySaveData, signerIDs []string) (*keygen.LocalPartySaveData, error)`
  - Mục đích: Tạo bản sao `LocalPartySaveData` phù hợp cho một nhóm signer con (tùy chỉnh, hiện chỉ copy/nếu cần sắp xếp ids).
  - Inputs: original localData, danh sách signerIDs.
  - Outputs: bản localData mới (hiện là shallow copy) hoặc error.
  - Side effects: sắp xếp signerIDs, sao chép struct.
  - Lưu ý: hiện hàm trả shallow copy; tùy dùng thực tế có thể cần rebuild index/ks tùy theo thứ tự.

- `GetOriginalIndex(localData *keygen.LocalPartySaveData, nodeID string) (int, error)`
  - Mục đích: Tìm chỉ số tương ứng của nodeID trong `localData.Ks` hoặc so sánh bằng hash.
  - Inputs: localData, nodeID.
  - Outputs: index hoặc error nếu không tìm thấy.
  - Lưu ý: so sánh sử dụng `id.String() == nodeID` hoặc bằng `Keccak256Hash(nodeID)`.

- `BuildSigningPartyIDs(localData *keygen.LocalPartySaveData, signerNodeIDs []string) (tss.SortedPartyIDs, error)`
  - Mục đích: Xây dựng `tss.SortedPartyIDs` cho signing flow (chỉ gọi `CreatePartyIDs` với signerNodeIDs hiện tại).
  - Inputs: localData, signerNodeIDs.
  - Outputs: partyIDs (sorted) hoặc error.
  - Side effects: không có nhiều logic hiện tại; có thể extend để re-map index dựa trên localData.

- `NewKeygenParty(params *tss.Parameters, outChan chan tss.Message, endChan chan *keygen.LocalPartySaveData) *keygen.LocalParty`
  - Mục đích: Wrapper constructor cho `keygen.NewLocalParty` (tách dependency trực tiếp khỏi chỗ gọi nếu cần mock).
  - Inputs: `params`, `outChan`, `endChan`.
  - Outputs: `*keygen.LocalParty`.
  - Side effects: gọi `keygen.NewLocalParty` và cast.
  - Lưu ý an toàn: cast `.(*keygen.LocalParty)` giả định implementation; nếu thư viện đổi, caller có thể panic.

- `NewSigningParty(msg *big.Int, params *tss.Parameters, key *keygen.LocalPartySaveData, outChan chan tss.Message, endChan chan *common.SignatureData) *signing.LocalParty`
  - Mục đích: Wrapper cho `signing.NewLocalParty`.
  - Inputs: message (hash), params, key (local save data), outChan, endChan.
  - Outputs: `*signing.LocalParty`.
  - Side effects: gọi bên ngoài library.

## Edge cases & lưu ý
- Mapping threshold: file rõ ràng áp dụng quy tắc "user threshold => tssThreshold = threshold - 1". Khi gọi từ API, hãy đảm bảo tài liệu API ghi rõ quy tắc này để tránh nhầm lẫn.
- `GeneratePartyID` dùng keccak(nodeID) để làm key. Nếu nodeID format thay đổi, PartyID mapping có thể không khớp qua các bản ghi cũ.
- `SerializeMessage`/`DeserializeMessage` giả định wire bytes từ `tss-lib` là đúng và `wrapper.From` nằm trong `partyIDs`. Nếu message đến từ node không nằm trong `partyIDs`, hàm trả lỗi và caller phải log/ignore.
- `NewKeygenParty`/`NewSigningParty` trả kết quả bằng cách cast concrete type của `tss-lib`. Nếu `tss-lib` thay đổi kiểu trả về, cast này có thể panic — cân nhắc chuyển sang interface `tss.Party` hoặc check kiểu an toàn `if p, ok := ....(*keygen.LocalParty); ok {}`.
- `PrepareKeysForSigning` hiện trả shallow copy; nếu localData có field phụ thuộc index/ordering, cần rebuild các maps/ks tương ứng.

## Gợi ý cải tiến
- Thay vì cast trực tiếp `.(*keygen.LocalParty)`/`.(*signing.LocalParty)`, export factory trả `tss.Party` interface hoặc cung cấp adapter để tránh panic khi thư viện thay đổi.
- Bổ sung unit tests cho `GetOriginalIndex`, `PrepareKeysForSigning`, `SerializeMessage`/`DeserializeMessage` bằng cách dùng test fixtures (fake LocalPartySaveData, fake tss messages).
- Nếu cần hỗ trợ resharing với subgroups, mở rộng `BuildSigningPartyIDs` để map lại các index dựa trên `localData.Ks`.
- Thêm logging debug trong `GetOriginalIndex` khi không tìm thấy để dễ chẩn đoán mismatch id vs hash.

## Tóm tắt nhanh (cheat-sheet)
- PartyID: GeneratePartyID(nodeID) => PartyID.Id == nodeID, key == keccak(nodeID)
- Params: CreateKeygenParams/ CreateSigningParams (userThreshold -> tssThreshold = threshold - 1)
- Message flow: SerializeMessage -> json.Marshal -> send via P2P; Receive -> json.Unmarshal -> DeserializeMessage -> party.Update
- Signatures: SignatureData (R,S,V) -> SignatureToBytes (r||s||v) -> SignatureToHex

---
