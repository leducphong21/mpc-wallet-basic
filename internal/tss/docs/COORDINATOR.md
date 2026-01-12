# Tài liệu: coordinator.go

Tài liệu này mô tả `internal/tss/coordinator.go` — thành phần điều phối (Coordinator) chịu trách nhiệm khởi tạo, thu thập trạng thái "ready" và phát tín hiệu bắt đầu các phiên TSS (keygen, signing, resharing). Tài liệu theo format giống `KEYGEN.md` (Tiếng Việt) và có phần mở rộng: giải thích ý nghĩa chi tiết của các loại tin nhắn điều phối (message types).

## Mục lục
- Tổng quan
- Các hằng số (message types) và ý nghĩa
- Các struct chính
- Luồng hoạt động (lifecycle) cho Keygen / Signing
- Các handler (xử lý message) — hành vi và side-effects
- Trạng thái chờ (PendingSession) và persist
- Đồng bộ hoá, timeout và lỗi
- Edge cases & gợi ý cải tiến
- Tóm tắt nhanh (cheat-sheet)

## Tổng quan
`Coordinator` là lớp kết nối giữa lớp mạng P2P và các manager TSS (KeygenManager, SigningManager, ResharingManager). Nhiệm vụ chính:
- Tiếp nhận các yêu cầu khởi tạo phiên từ API (InitiateKeygen / InitiateSign) và phát thông điệp khởi tạo (broadcast) ra mạng.
- Lắng nghe các thông điệp tham gia / ready / start từ các node khác để chờ khi tất cả parties sẵn sàng.
- Khi đủ mọi parties ready, phát tín hiệu start để các node bắt đầu protocol TSS.
- Định tuyến các tin nhắn vòng TSS (MsgTypeTSSRound) tới message manager/session handler phù hợp.

Coordinator giữ một map các `PendingSession` (phiên đang chờ các node ready) để theo dõi tình trạng trước khi protocol TSS thực sự bắt đầu.

## Các hằng số (message types) và ý nghĩa
Phần này giải thích từng Message Type được định nghĩa trong `coordinator.go`. Với mỗi loại, mô tả ý nghĩa, ai produce, ai consume và khi nào dùng.

- `MsgTypeKeygenInit = "keygen_init"`
  - Ý nghĩa: Thông điệp khởi tạo một phiên tạo khoá phân tán (key generation).
  - Producer: node phát (initiator) khi gọi `InitiateKeygen`.
  - Consumer: tất cả node được liệt kê trong `PartyIDs` (các party tham gia keygen). Non-party có thể bỏ qua tin nhắn.
  - Nội dung: `KeygenInitMessage` (SessionID, WalletID, WalletName, Threshold, TotalParts, PartyIDs, Initiator).
  - Khi dùng: để khởi động bước chuẩn bị (prepare) trên mọi node — các node nhận sẽ gọi `keygenMgr.PrepareKeygen` để tạo session và bật handler tin nhắn.

- `MsgTypeKeygenJoin = "keygen_join"`
  - Ý nghĩa: (tương thích cũ) thông báo một node muốn tham gia phiên keygen.
  - Producer: node client hoặc coordinator (tùy triển khai cũ).
  - Consumer: Coordinator (để mark node joined) / các peer khác nếu broadcast.
  - Nội dung: `JoinMessage` (SessionID, PartyID).
  - Khi dùng: hiếm trong code hiện tại; coordinator vẫn lắng nghe để hỗ trợ backward-compat.

- `MsgTypeKeygenReady = "keygen_ready"`
  - Ý nghĩa: Node báo rằng đã chuẩn bị xong cho phiên keygen (prepared and able to receive TSS messages).
  - Producer: mỗi node sau khi `PrepareKeygen` thành công sẽ broadcast `ReadyMessage`.
  - Consumer: Coordinator (để cập nhật `PendingSession.ReadyNodes`) và các peer khác (tùy dùng).
  - Nội dung: `ReadyMessage` (SessionID, PartyID, ReadyList optional).
  - Khi dùng: dùng để triển khai "barrier" — coordinator đợi tất cả party IDs trong InitMsg đã ready trước khi gửi Start.

- `MsgTypeKeygenStart = "keygen_start"`
  - Ý nghĩa: Tín hiệu bắt đầu protocol keygen — khi coordinator xác nhận mọi node đã ready.
  - Producer: coordinator (thường là initiator hoặc node được ấn định) sau khi tất cả Ready nhận đủ.
  - Consumer: mọi party trong phiên — khi nhận, các node lấy session từ KeygenManager và gọi `session.Start()`.
  - Nội dung: `StartMessage` (SessionID).
  - Khi dùng: đây là cờ để chuyển từ trạng thái "prepared" sang "running" (thực thi `party.Start()`).

- `MsgTypeSignInit = "sign_init"`
  - Ý nghĩa: Thông báo khởi tạo một phiên ký phân tán.
  - Producer: node initiator gọi `InitiateSign`.
  - Consumer: các node trong danh sách `PartyIDs` (những người tham gia ký).
  - Nội dung: `SignInitMessage` (SessionID, WalletID, Message, PartyIDs, Initiator).
  - Khi dùng: để mọi node chuẩn bị session ký (`signingMgr.PrepareSigning`) và sau đó gửi ready.

- `MsgTypeSignJoin = "sign_join"`
  - Ý nghĩa: (tương thích cũ) thông báo join cho signing.
  - Producer: client / nodes cũ.
  - Consumer: Coordinator / peers.
  - Khi dùng: ít dùng trong luồng hiện tại nhưng để giữ tương thích.

- `MsgTypeSignReady = "sign_ready"`
  - Ý nghĩa: Node báo đã sẵn sàng cho phiên ký.
  - Producer: node sau khi `PrepareSigning` thành công.
  - Consumer: Coordinator (đếm ready nodes).
  - Nội dung: `ReadyMessage`.
  - Khi dùng: coordinator đợi đủ ready rồi phát `MsgTypeSignStart`.

- `MsgTypeSignStart = "sign_start"`
  - Ý nghĩa: Tín hiệu bắt đầu protocol signing.
  - Producer: Coordinator (hoặc initiator sau khi đủ nodes ready).
  - Consumer: Các party signing — khi nhận sẽ gọi `SigningSession.Start()`.
  - Nội dung: `StartMessage`.

- `MsgTypeReshareInit = "reshare_init"` và `MsgTypeReshareJoin = "reshare_join"`
  - Ý nghĩa: (được khai báo nhưng trong file hiện tại coordinator chỉ định nghĩa hằng số) dùng để khởi tạo/ tham gia resharing (tái phân phối key share) nếu triển khai.
  - Producer/Consumer: tương tự Keygen/Sign init/join nhưng với payload resharing (old/new party lists, thresholds).

- `MsgTypeTSSRound = "tss_round"`
  - Ý nghĩa: Tin nhắn vòng (round) của chính protocol TSS — chứa wire bytes của `tss-lib` (đã được bọc `MessageWrapper`).
  - Producer: node (local `party`) khi emit message (qua `outChan` và `SerializeMessage`), hoặc P2P broker khi forward.
  - Consumer: Coordinator -> `msgManager.SendToSession` để chuyển tin nhắn đến handler session tương ứng (đã được tạo bởi manager khi Prepare).
  - Nội dung: `types.P2PMessage` với `Type = MsgTypeTSSRound`, `SessionID`, `Data` (JSON bytes of MessageWrapper)
  - Khi dùng: tất cả traffic round-to-round giao tiếp giữa các parties sẽ dùng message type này để định tuyến đến session.

> Ghi chú chung: Các message Init/Ready/Start là control-plane (coordinator-level). `MsgTypeTSSRound` là data-plane (giao tiếp thực thi protocol). Coordinator xử lý control-plane messages để quản lý lifecycle; TSS messages được định tuyến qua msgManager tới sessions.

## Các struct chính
- `Coordinator`
  - Các field chính: `p2pHost *p2p.P2PHost`, `msgManager *p2p.MessageManager`, `keygenMgr *KeygenManager`, `signingMgr *SigningManager`, `resharingMgr *ResharingManager`, `localNodeID string`.
  - `pendingSessions map[string]*PendingSession` để theo dõi các phiên chưa bắt đầu (đang chờ ready).
  - `ctx` và `cancel` để huỷ coordinator.
  - `log *logrus.Entry` cho logging.

- `PendingSession`
  - ID, Type ("keygen"/"sign"/"reshare"), `InitMsg` (interface{} giữ KeygenInitMessage hoặc SignInitMessage), `ReadyNodes map[string]bool`, `StartTime`.
  - Mục đích: lưu trạng thái tạm thời trước khi phiên chuyển sang running.

## Luồng hoạt động (lifecycle)
Dưới đây mô tả flow điển hình cho Keygen và Signing — resharing tương tự khái niệm.

1) Initiator gọi API `InitiateKeygen` / `InitiateSign`:
   - Coordinator nhận request, tạo `SessionID`, tạo `InitMessage` tương ứng và lưu `PendingSession`.
   - Coordinator broadcast `InitMessage` (MsgTypeKeygenInit / MsgTypeSignInit) tới P2P.
   - Coordinator gọi `PrepareKeygen` / `PrepareSigning` cục bộ cho chính node initiator để tạo session handler (nhận TSS messages sau này).
   - Node initiator đánh dấu bản thân sẵn sàng (pending.ReadyNodes[localNodeID]=true) và chờ các ready messages từ các node khác.

2) Peers nhận `InitMessage`:
   - Mỗi peer kiểm tra xem local node có nằm trong `PartyIDs`. Nếu có, peer gọi `PrepareKeygen` / `PrepareSigning` để tạo session handler và sau đó broadcast `ReadyMessage` (MsgTypeKeygenReady / MsgTypeSignReady).
   - Coordinator lắng nghe `ReadyMessage` và cập nhật `PendingSession.ReadyNodes`.

3) Khi coordinator thấy tất cả `PartyIDs` đã ready (kiểm tra `pending.ReadyNodes`), coordinator broadcast `StartMessage` (MsgTypeKeygenStart / MsgTypeSignStart).
   - Mỗi peer khi nhận Start lấy session (manager.GetSession) và gọi `session.Start()` — chuyển session từ prepared -> running (tạo party, party.Start()).

4) Protocol TSS chạy — tất cả TSS round messages (MsgTypeTSSRound) được gửi/nhận thông qua message manager và session handlers. Coordinator đóng vai trò định tuyến control messages, không can thiệp vào wire bytes TSS.

## Các handler (xử lý message) — hành vi và side-effects
Coordinator đăng ký handler cho các message types khi `Start()`:

- `handleKeygenInit` / `handleSignInit`:
  - Unmarshal init message.
  - Nếu local node nằm trong PartyIDs thì tạo PendingSession và gọi manager.Prepare* để tạo session handler.
  - Sau Prepare thành công, gửi `ReadyMessage` để thông báo.
  - Side-effects: persist PendingSession in-memory; gọi manager.Prepare* (tạo P2P session handler và lưu trạng thái session vào repo).

- `handleKeygenReady` / `handleSignReady`:
  - Unmarshal ReadyMessage và set pending.ReadyNodes[PartyID] = true.
  - Side-effects: cập nhật in-memory map; không persist.

- `handleKeygenStart` / `handleSignStart`:
  - Unmarshal StartMessage, lấy session bằng manager.GetSession và gọi `session.Start()` nếu session tồn tại.
  - Side-effects: khởi chạy TSS cục bộ (session.Start()).

- `handleTSSRound`:
  - Nhận `types.P2PMessage` có Type = MsgTypeTSSRound và chỉ định định tuyến tới session thông qua `msgManager.SendToSession(msg.SessionID, msg)`.
  - Nếu session không tồn tại -> log/debug và drop.
  - Side-effects: không alter data; chỉ định tuyến.

## Trạng thái chờ (PendingSession) và persist
- `PendingSession` chỉ lưu in-memory trong `Coordinator.pendingSessions`.
- Khi user gọi API `Initiate*`, coordinator tạo và persist session state cho manager (`sessionRepo.SaveSession`) trong bước Prepare* của manager — coordinator không trực tiếp ghi repository ngoài các hành động gián tiếp.
- Coordinator expose helper `GetPendingSessionState` và `ListPendingSessionStates` để map `PendingSession` thành `types.SessionState` (dùng cho API/monitoring).

## Đồng bộ hoá, timeout và lỗi
- Coordinator sử dụng `sessionsMu` (RWMutex) để bảo vệ `pendingSessions` map (đọc/ghi concurrent-safe).
- `waitForReady(ctx, sessionID, partyIDs)` chịu trách nhiệm chặn luồng initiator cho tới khi tất cả parties báo ready hoặc timeout (30s) hoặc ctx cancelled.
- Khi `waitForReady` timeout/ctx cancelled -> trả lỗi và initiator có thể cleanup — hiện coordinator không tự động xoá `PendingSession` khi timeout; caller cần cleanup nếu muốn.
- Kịch bản lỗi phổ biến:
  - Một số node không phản hồi -> `waitForReady` timeout.
  - Prepare fail (manager.Prepare* lỗi) -> coordinator log và trả lỗi cho caller.
  - Broadcast message thất bại -> trả lỗi ngay từ Initiate*.

## Edge cases & gợi ý cải tiến
- Reentrancy / duplicate Init: nếu một initiator gửi Init message hai lần hoặc sessionID trùng, coordinator hiện ghi pendingSessions[sessionID] = pending mà không kiểm tra tồn tại trước — có thể kiểm tra duplicate và trả lỗi hoặc ignore.
- Cleanup khi timeout: khi `waitForReady` timeout, nên xoá `PendingSession` hoặc đánh dấu failed; hiện code trả lỗi nhưng vẫn giữ pending session.
- Authorization / authentication: hiện coordinator dựa vào node IDs — không có verify thêm (như signature trên init messages). Có thể thêm xác thực để tránh giả mạo initiator.
- Backpressure & scale: Broadcast/Receive của ready/start trên PubSub heavy-load có chậm; có thể mở cấu hình timeout hoặc retry/backoff.
- Support resharing: mặc dù có hằng số `MsgTypeReshareInit/Join`, coordinator chưa implement handlers cho resharing — có thể bổ sung tương tự keygen/sign flows.
- Observability: thêm metrics (counters/time histograms) cho số sessions initiated, time-to-start, timeout occurrences.

## Tóm tắt nhanh (cheat-sheet)
- Control-plane messages: keygen_init / keygen_ready / keygen_start / sign_init / sign_ready / sign_start — dùng để đồng bộ lifecycle (prepare -> ready -> start).
- Data-plane message: tss_round — chứa wire bytes TSS và được định tuyến tới session handler.
- Flow: Initiate -> Broadcast Init -> Peers Prepare -> Broadcast Ready -> Coordinator waits -> Broadcast Start -> Sessions Start (session.Start -> party.Start)
- Session lifecycle tracked in: Coordinator.pendingSessions (pre-start) và Manager.sessions (prepared/running)

---

## Sequence diagram (Mermaid)

Dưới đây là sơ đồ tuần tự (Mermaid) minh hoạ luồng điển hình: initiator broadcast Init, peers gọi Prepare, broadcast Ready, coordinator phát Start, rồi các session bắt đầu và trao đổi các TSS round messages.

```mermaid
sequenceDiagram
    autonumber
    participant Initiator
    participant Coordinator
    participant P2P as PubSub
    participant Peer1 as Peer
    participant Peer2 as Peer
    participant Session as SessionHandler

    Initiator->>Coordinator: InitiateKeygen(SignInit) (sessionID, partyIDs, ...)
    Coordinator->>P2P: Broadcast keygen_init / sign_init (to partyIDs)
    P2P->>Peer1: keygen_init
    P2P->>Peer2: keygen_init

    alt peer is in partyIDs
        Peer1->>Peer1: PrepareKeygen()/PrepareSigning() (create session handler)
        Peer1->>P2P: keygen_ready / sign_ready
        Peer2->>Peer2: PrepareKeygen()/PrepareSigning()
        Peer2->>P2P: keygen_ready / sign_ready
    end

    P2P->>Coordinator: keygen_ready / sign_ready (collected)
    Coordinator->>Coordinator: check all ReadyNodes
    alt all ready
        Coordinator->>P2P: Broadcast keygen_start / sign_start
        P2P->>Peer1: keygen_start
        P2P->>Peer2: keygen_start

        Peer1->>Peer1: session.Start() -> party.Start()
        Peer2->>Peer2: session.Start() -> party.Start()

        Peer1->>P2P: tss_round (MessageWrapper JSON)
        P2P->>Coordinator: tss_round (routed)
        Coordinator->>Session: msgManager.SendToSession(sessionID, p2pMsg)
        Session->>Peer2: deliver to local session handler -> party.Update(parsedMsg)
    else not all ready
        Coordinator->>Coordinator: wait / timeout
    end

    Note right of Session: TSS protocol proceeds with many rounds
```
