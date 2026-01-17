# TSS module overview

This document provides an overview of the `tss` module in the project: goals, main architecture, processing flows, important interfaces, and basic operational guidance. It's intended to help new developers quickly understand how the module is organized and how it integrates with other parts of the system.

## Goals

The `tss` (Threshold Signature Scheme) module supplies components to run distributed ECDSA/TSS protocols: key generation, resharing, signing, and coordination. Its primary goals are:

- Implement secure multi-party TSS protocols.
- Separate responsibilities between coordination, protocol logic, and network/P2P layer.
- Expose internal APIs for other components (for example `wallet`, `api`) to use.

## High-level architecture

Key files inside `internal/tss` and their responsibilities:

- `coordinator.go`: Coordinator logic for TSS sessions — grouping nodes, creating sessions, tracking session lifecycle and coordinating start/ready signals. The coordinator gathers metadata, triggers protocol runs and handles common session-level errors.
- `keygen.go`: Implements the key generation flow. Contains helpers and session management for distributed key generation among parties.
- `resharing.go`: Implements resharing flows used to redistribute shares when participants or thresholds change.
- `signing.go`: Implements distributed signing flows — coordination and session handling to produce signatures across parties.
- `party.go`: Represents a `party` (a local participant in a protocol) and provides local state management, parameters and the interface for processing incoming/outgoing protocol messages.

Note: the TSS module itself does not implement raw P2P transport. It integrates with the `internal/p2p` layer through message handlers (see `internal/api` and `internal/p2p`) to exchange protocol messages between parties.

## Processing flow (overview)

A typical high-level flow is:

1. Node startup: the node's P2P `node` component (in `internal/p2p`) initializes the P2P host and registers message handlers.
2. Session creation: a client (for example the wallet service or an HTTP API) requests a keygen/sign/reshare operation through the API layer.
3. Coordinator: the coordinator creates a new session/round, determines the set of participating parties and broadcasts/initiate the session setup.
4. Parties: each party prepares local state (via `party.go`), performs local protocol steps, and sends/receives protocol messages over P2P.
5. Completion: when the protocol reaches completion conditions (e.g., enough shares or threshold achieved), parties assemble results (key share / signature) and return the outcome to the caller.

## Important interfaces and entry points

- API handlers in `internal/api` (for example `keygen_handlers.go`, `signing_handlers.go`) are the integration points between external clients (HTTP/CLI) and the TSS logic. These handlers validate input and call into the `tss` layer.
- `coordinator.go` exposes APIs to create and manage sessions. External components rarely interact directly with low-level `party` objects; instead they go through the coordinator or dedicated manager APIs.

## Data and storage

- The TSS module must persist local key share data, session state, and session metadata. In this project those responsibilities are implemented in `internal/storage` (for example `keyshare_repo.go`, `session_repo.go`).
- Storage must be protected (access control, encryption at rest when required). See `internal/storage/LEVELDB.md` for the default LevelDB setup used by the project.

## Configuration

- Node configuration (peer addresses, host options) live in the `configs/` directory (e.g. `node1.yaml`, `node2.yaml`).
- TSS-specific parameters are typically provided via code or top-level configuration; check `internal/config/config.go` to see how configuration is loaded and propagated.

## Testing and debugging

- Unit tests and fake handlers: the `internal/api` package contains `fake_*_handlers.go` files used for unit and integration tests to simulate coordinator and party behavior.
- When debugging protocol executions, enable verbose logging at the P2P and TSS layers to inspect messages exchanged between parties.
- A recommended testing strategy is to run small end-to-end scenarios (for example 3 parties) locally using the `node*.yaml` configs and inspect logs to validate keygen/resharing/sign flows.

## Common issues

- Not enough parties online: protocols may stall or fail; retrying or reconfiguring the participant set may be necessary.
- Session stalls due to message ordering or timeouts: increase timeouts or implement retransmission and ordering guarantees.
- Storage corruption or keyshare loss: ensure secure backups and safe synchronization strategies.

---
