mpc-core — Usage & Quickstart

This document explains what the mpc-core project is, how the repository is organized, how to configure and run nodes, and includes a few cURL examples to exercise the HTTP API.

Table of contents
- Project overview
- Repository layout (important files)
- Prerequisites
- Configuration
- Setup
- Running a node (single / multiple)
- API examples (cURL)
- Troubleshooting & next steps

Project overview

mpc-core is a minimal MPC (Multi-Party Computation) wallet node implementation. It provides:
- P2P networking to talk to other nodes
- Storage for keyshares and wallet metadata
- TSS (threshold signature scheme) managers for key generation, signing and resharing
- An HTTP API to manage wallets and to request signing operations

This repository's entrypoint for the node process is `cmd/node/main.go`.

Repository layout (important files)
- cmd/node/main.go — program entrypoint and CLI flags
- configs/ — example node configuration files (use these or create your own)
- internal/config/ — configuration loader and defaults
- internal/api/ — HTTP server and handlers for wallet/TSS operations
- internal/p2p/ — P2P host, discovery and message manager
- internal/storage/ — storage layer, keyshare and wallet repositories
- internal/tss/ — TSS managers and coordinator implementations
- data/ — example data directory layout (where keys, keyshares and DB files live)

Prerequisites
- Go toolchain (Go modules supported). Use the Go version in `go.mod` if you need a reference.
- git (optional, for cloning/updating repository)
- curl (for testing the HTTP API)

Configuration

The node reads configuration from a YAML file (default `config.yaml` or one of the files in `configs/`). You can also override settings using command-line flags (see `cmd/node/main.go`):
- -config (string) : path to config file (default `config.yaml`)
- -node-id (string) : node ID to override the config value
- -p2p-port (int) : P2P network port override
- -api-port (int) : API port override
- -data-dir (string) : data directory override
- -log-level (string) : logging level override (debug, info, warn, error)

Important config fields to check in your config YAML file:
- node.id and node.key_file — node identity and location of the node private key
- p2p.listen_addr / p2p.port / p2p.bootstrap_peers — P2P network settings
- api.host / api.port / api.enable_auth / api.auth_token — HTTP API settings
- storage.data_dir / storage.keyshare_dir — where DB and keyshares are stored
- tss.keygen_timeout / tss.sign_timeout — TSS timeouts (seconds)
- log.level — logging level

Setup (build & prepare data directories)

1. From the project root, download dependencies:

```powershell
go mod download
```

2. Build the node binary (optional; you can also `go run` directly):

```powershell
go build -o bin/node ./cmd/node
```

3. Prepare data directories and key files.
- The repo contains a `data/` folder showing an example layout. A typical layout is `data/<node-name>/` and inside it a node key (e.g. `node1.key`) and storage DB files.
- Ensure the locations referenced by your config file (storage.data_dir, node.key_file) exist and are readable/writable by the process.

Running a node

Quick start (single node, using an example config):

```powershell
# run directly using an example config
go run ./cmd/node -config configs/node1.yaml
```

Or run the built binary:

```powershell
./bin/node -config configs/node1.yaml
```

Running multiple nodes on one machine

- Use the example configs in `configs/` (node1.yaml, node2.yaml, node3.yaml). Each config should contain a different API port, P2P port and data directory.
- Start one process per config file, for example in separate terminals:

```powershell
# terminal 1
go run ./cmd/node -config configs/node1.yaml

# terminal 2
go run ./cmd/node -config configs/node2.yaml

# terminal 3
go run ./cmd/node -config configs/node3.yaml
```

You can also override settings via flags instead of editing the config files:

```powershell
# run a node with overrides
go run ./cmd/node -config configs/node1.yaml -api-port 8082 -p2p-port 9002 -data-dir ./data/node2 -node-id node-2
```

API examples (cURL)

Replace the host:port with the values from your `api.host`/`api.port` settings (below I assume the API is available on localhost:8081).

1) Create a wallet (key generation is orchestrated by the TSS keygen manager):

```bash
curl --location 'http://localhost:8081/api/v1/wallets' \
--header 'Content-Type: application/json' \
--data '{
    "name": "mpc-phongld-1",
    "threshold": 2,
    "total_parts": 3,
    "party_ids": ["node-1", "node-2", "node-3"]
}'
```

2) Request a message signature from a wallet (two signers in this example):

```bash
curl --location 'http://localhost:8081/api/v1/sign/message' \
--header 'Content-Type: application/json' \
--data '{
    "wallet_id": "eaf56b62-b3d2-449c-b3e5-5f687379c257",
    "message": "Hello, MPC!",
    "signer_ids": ["node-1", "node-2"]
  }'
```

3) Request a transaction signature (Ethereum-like transaction fields shown):

```bash
curl --location 'http://localhost:8081/api/v1/sign/transaction' \
--header 'Content-Type: application/json' \
--data '{
  "wallet_id": "eaf56b62-b3d2-449c-b3e5-5f687379c257",
  "to": "0x742d35Cc6634C0532925a3b844Bc9e7595f0bEb0",
  "value": "1000000000000000000",
  "data": "",
  "nonce": 0,
  "gas_price": "20000000000",
  "gas_limit": 21000,
  "chain_id": 1,
  "party_ids": ["node-1", "node-2"]
}'
```

Note on response times

- Some operations—especially TSS key generation and multi-party signing—may take around 1–2 minutes to complete depending on network conditions, the number of participating nodes, and node workload. When testing with `curl`, please allow up to 2 minutes for a response and consider increasing client-side timeouts if needed.

Notes on authentication


Troubleshooting

- Port conflicts: if the API or P2P ports are already in use, change the ports in the config or use the `-api-port` / `-p2p-port` flags.
- Missing node key files: the node's private key file path must match `node.key_file` in your config. Ensure the file exists and the process has permission to read it.
- Data directory permissions: make sure the process can create and write files under `storage.data_dir`.
- Bootstrap/peers: nodes need to be able to find each other via configured bootstrap peers or discovery. Check `p2p.bootstrap_peers` and verify network connectivity.
- Logs: increase verbosity by setting `log.level` to `debug` in config or via `-log-level debug`.