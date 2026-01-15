# Document: party.go

This document describes the contents and behavior of `internal/tss/party.go` (helper functions and wrappers used by TSS flows). It is an English translation of the original Vietnamese file and follows the same format as `KEYGEN.md`: overview, main structs/concepts, detailed function list (inputs/outputs/side-effects), edge cases, improvement suggestions, and a quick cheatsheet.

## Table of Contents
- Overview
- Main structs / concepts
- Detailed function list (inputs / outputs / side-effects)
- Edge cases & notes
- Improvement suggestions
- Quick cheatsheet

## Overview

`party.go` contains helper utilities shared by keygen and signing flows: generating `tss.PartyID` from a nodeID, building `tss.Parameters`, serializing/deserializing wire bytes for `tss-lib` messages, extracting ECDSA public keys from `LocalPartySaveData`, and utilities for signature conversion (R/S/V). The file also exposes small constructor wrappers (`NewKeygenParty`, `NewSigningParty`) to isolate direct `tss-lib` dependencies and make testing/mocking easier.

The file's goals:
- Standardize mapping between the application's domain (nodeID, wallet) and TSS primitives (PartyID, Parameters, ParsedMessage).
- Provide reusable helpers to reduce duplication across sessions (keygen/resharing/signing).

## Main structs / concepts
- LocalParty (internal concept) — container for a local party's data (PartyID, Parameters, LocalPartySaveData, Key-related fields). Used as an in-memory holder when needed.
- PartyIDGenerator — (currently a placeholder) intended for sequential PartyID generation if required in the future.
- MessageWrapper — JSON envelope for sending TSS wire bytes over P2P: From/To/IsBroadcast/Data (raw wire bytes)/Round.
- SignatureData — structure holding R and S as *big.Int and V (recovery id) as int.

## Detailed function list

- `GeneratePartyID(nodeID string, index int) *tss.PartyID`
  - Purpose: Create a `tss.PartyID` from a `nodeID` (uses Keccak hash as the internal key).
  - Inputs: `nodeID` string, `index` int (reserved for future use; not used in hashing today).
  - Outputs: `*tss.PartyID` where `PartyID.Id == nodeID` and the internal key is keccak(nodeID).
  - Side-effects: none.
  - Note: `PartyID.Id` equals the original `nodeID`, so lookups/comparisons can use `PartyID.Id`.

- `CreatePartyIDs(nodeIDs []string) tss.SortedPartyIDs`
  - Purpose: Convert a slice of `nodeIDs` into `tss.SortedPartyIDs` required by tss-lib.
  - Inputs: slice of nodeIDs.
  - Outputs: `tss.SortedPartyIDs` sorted by the PartyID key.
  - Side-effects: calls `GeneratePartyID` for each node and `tss.SortPartyIDs`.
  - Note: Sorting is required because tss-lib maps parties based on this deterministic order.

- `GetPartyIndex(sortedPartyIDs tss.SortedPartyIDs, nodeID string) int`
  - Purpose: Return the index of the party whose `Id == nodeID` in the sorted list.
  - Inputs: `sortedPartyIDs`, `nodeID`.
  - Outputs: index >= 0 if found, or -1 if not.

- `CreateKeygenParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold, total int) *tss.Parameters`
  - Purpose: Build `tss.Parameters` for key generation.
  - Inputs: `partyIDs` (sorted), `partyID` (local PartyID), `threshold` (user-friendly threshold), `total` (total parties).
  - Outputs: `*tss.Parameters` or `nil` if `partyID` is not present in `partyIDs`.
  - Side-effects: calls `tss.NewPeerContext` and `tss.NewParameters` with `tssThreshold = threshold - 1` (tss-lib expects t = threshold-1).
  - Common issue: returns `nil` if `ourPartyID` is not found — callers must handle this case.

- `CreateSigningParams(partyIDs tss.SortedPartyIDs, partyID *tss.PartyID, threshold int) *tss.Parameters`
  - Purpose: Same as `CreateKeygenParams` but for signing flows; converts user threshold to tss-lib threshold.

- `PublicKeyToAddress(pubKey *ecdsa.PublicKey) string` and `PublicKeyToHex(pubKey *ecdsa.PublicKey) string`
  - Purpose: Convert an ECDSA public key to an Ethereum-style address (hex) and to a hex string representing public key bytes.
  - Inputs: `*ecdsa.PublicKey`.
  - Outputs: string address or hex string.

- `GetPublicKeyFromLocalData(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, error)`
  - Purpose: Extract an ECDSA public key from `LocalPartySaveData` (the save data returned by keygen).
  - Inputs: `LocalPartySaveData` from tss-lib.
  - Outputs: `*ecdsa.PublicKey` and error.
  - Side-effects: none; constructs `ecdsa.PublicKey` from stored X/Y coordinates.

- `RecoverPublicKey(localData *keygen.LocalPartySaveData) (*ecdsa.PublicKey, string, error)`
  - Purpose: Convenience wrapper to return both public key and its Ethereum address.
  - Inputs: `LocalPartySaveData`.
  - Outputs: `(pubKey, address, error)`.

- `MessageWrapper` struct
  - Purpose: JSON envelope for P2P transport of TSS wire bytes.
  - Fields: `From string`, `To string` (empty for broadcast), `IsBroadcast bool`, `Data []byte`, `Round int` (optional).
  - Note: `To` is used for point-to-point messages.

- `SerializeMessage(msg tss.Message) (*MessageWrapper, error)`
  - Purpose: Obtain wire bytes from `tss.Message` (msg.WireBytes()) and build a `MessageWrapper` with metadata (`From`, `IsBroadcast`, `To`).
  - Inputs: `tss.Message`.
  - Outputs: `*MessageWrapper` or error.
  - Side-effects: none; callers typically JSON-marshal the wrapper and send via P2P.

- `DeserializeMessage(wrapper *MessageWrapper, partyIDs tss.SortedPartyIDs) (tss.ParsedMessage, error)`
  - Purpose: Use `wrapper.From` to locate the sending party in `partyIDs` and call `tss.ParseWireMessage` on the wrapper's data.
  - Inputs: `MessageWrapper`, `partyIDs`.
  - Outputs: `tss.ParsedMessage` or error if sender not found or parse fails.

- `SignatureData` struct + `GetSignature(signData *common.SignatureData) *SignatureData`
  - Purpose: Convert `common.SignatureData` (byte slices) from tss-lib into a `SignatureData` struct with `big.Int` R and S and integer V.
  - Inputs: `*common.SignatureData`.
  - Outputs: `*SignatureData`.

- `SignatureToBytes(sig *SignatureData) []byte` and `SignatureToHex(sig *SignatureData) string`
  - Purpose: Convert signature into 65-byte format (r||s||v) and corresponding hex string.
  - Inputs: `*SignatureData`.
  - Outputs: []byte (65 bytes) or hex string.
  - Side-effects: ensure R and S are left-padded to 32 bytes each; V occupies the last byte.

- `PrepareKeysForSigning(localData *keygen.LocalPartySaveData, signerIDs []string) (*keygen.LocalPartySaveData, error)`
  - Purpose: Create a copy of `LocalPartySaveData` suitable for a subgroup of signers (currently performs a shallow copy and may sort signerIDs).
  - Inputs: original `localData`, `signerIDs` subset.
  - Outputs: new `LocalPartySaveData` (shallow copy) or error.
  - Side-effects: sorts signerIDs and copies the struct.
  - Note: As implemented today this is a shallow copy; if localData contains index-dependent structures the function may need to rebuild those mappings.

- `GetOriginalIndex(localData *keygen.LocalPartySaveData, nodeID string) (int, error)`
  - Purpose: Find the index corresponding to `nodeID` in `localData` (for example within `localData.Ks`) using stored IDs or hash comparison.
  - Inputs: `localData`, `nodeID`.
  - Outputs: index or error if not found.
  - Note: Comparison may use `id.String() == nodeID` or a keccak(nodeID) match.

- `BuildSigningPartyIDs(localData *keygen.LocalPartySaveData, signerNodeIDs []string) (tss.SortedPartyIDs, error)`
  - Purpose: Build `tss.SortedPartyIDs` for a signing subgroup. Currently this calls `CreatePartyIDs` with `signerNodeIDs` but may be extended to remap indices based on `localData`.
  - Inputs: `localData`, `signerNodeIDs`.
  - Outputs: sorted party IDs or error.

- `NewKeygenParty(params *tss.Parameters, outChan chan tss.Message, endChan chan *keygen.LocalPartySaveData) *keygen.LocalParty`
  - Purpose: Wrapper constructor for `keygen.NewLocalParty` so callers can avoid direct dependency on the concrete tss type.
  - Inputs: `params`, `outChan`, `endChan`.
  - Outputs: `*keygen.LocalParty`.
  - Side-effects: calls `keygen.NewLocalParty` and casts the result.
  - Safety note: the cast `.(*keygen.LocalParty)` assumes the library returns this concrete type; if the library changes the cast may panic.

- `NewSigningParty(msg *big.Int, params *tss.Parameters, key *keygen.LocalPartySaveData, outChan chan tss.Message, endChan chan *common.SignatureData) *signing.LocalParty`
  - Purpose: Wrapper for `signing.NewLocalParty`.
  - Inputs: message (hash), `params`, `key` (local save data), `outChan`, `endChan`.
  - Outputs: `*signing.LocalParty`.
  - Side-effects: calls into the external library.

## Edge cases & notes
- Threshold mapping: the code uses the convention `userThreshold -> tssThreshold = threshold - 1`. Be explicit in API docs about this to avoid client confusion.
- `GeneratePartyID` uses `keccak(nodeID)` as the PartyID key. If the `nodeID` format changes across versions, PartyID mapping may break relative to previously stored data.
- `SerializeMessage`/`DeserializeMessage` assume the wire bytes from `tss-lib` are valid and that `wrapper.From` exists in `partyIDs`. If a message arrives from a sender not present in `partyIDs`, the function returns an error and callers should log or ignore it.
- `NewKeygenParty`/`NewSigningParty` perform concrete casts to library types; if the library changes return types these casts may panic—prefer returning `tss.Party` interfaces or perform safe type assertions.
- `PrepareKeysForSigning` currently returns a shallow copy. If `localData` contains fields that depend on party order/index, the function must rebuild those fields for the signer subgroup.

## Improvement suggestions
- Instead of directly casting to `*keygen.LocalParty`/`*signing.LocalParty`, have factory functions return the `tss.Party` interface or provide adapters to avoid panics if the library changes.
- Add unit tests for `GetOriginalIndex`, `PrepareKeysForSigning`, and `SerializeMessage`/`DeserializeMessage` using test fixtures (fake `LocalPartySaveData`, fake tss messages).
- If subgroup resharing is required, extend `BuildSigningPartyIDs` so it remaps indices using `localData` and reconstructs required index-based metadata.
- Add debug logs in `GetOriginalIndex` when a lookup fails to ease diagnosis of ID vs hash mismatches.

## Quick cheatsheet
- PartyID: `GeneratePartyID(nodeID)` => `PartyID.Id == nodeID`, key = keccak(nodeID)
- Params: `CreateKeygenParams` / `CreateSigningParams` (userThreshold -> tssThreshold = threshold - 1)
- Message flow: `SerializeMessage` -> json.Marshal -> send via P2P; Receive -> json.Unmarshal -> `DeserializeMessage` -> `party.Update`
- Signatures: `SignatureData` (R,S,V) -> `SignatureToBytes` (r||s||v) -> `SignatureToHex`

---
