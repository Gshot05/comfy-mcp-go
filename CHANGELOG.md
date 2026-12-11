# Changelog

## v0.1.2

- Added non-blocking GPU file locking before the ComfyUI queue check. The lock remains held through the LLM recovery attempt. Contention returns `Generator is busy`, and a system lock error stops the call before any backend request.
- Added optional `COMFY_MCP_GPU_LOCK_ID`, defaulting to `default`. The lock coordinates instances under one OS account that use the same key. Direct ComfyUI requests and other accounts or machines are outside its scope.
- The OS releases the lock on process exit. The lock file stays in place, and a forcibly terminated process may leave the LLM unloaded.
- Added tests with two independent MCP processes against shared HTTP stubs. Windows x64 was tested natively. The downloadable macOS ARM64 binary was cross-compiled on Windows.

### macOS Validation

On 2026-12-11, HQ tested a native ARM64 build from release commit [`6e9161fce028a8cbb8ab1fa22c8d238b9082aee4`](https://github.com/Gshot05/comfy-mcp-go/commit/6e9161fce028a8cbb8ab1fa22c8d238b9082aee4) on a MacBook Pro with M5 Pro (Apple Silicon), macOS 27.2.1, and Go 1.26.12.

| Check | Result |
| --- | --- |
| Native ARM64 build | PASS |
| `go test -race` | 15/15 PASS in 7.625 s, zero race warnings |
| `go vet` | PASS |
| MCP stdio | PASS |
| Interprocess locking under contention, errors, cancellation, and forced termination | PASS |

The test used the release source and shared HTTP stubs. It did not test real image generation on macOS, physical GPU resource management, or execution of the downloaded release binary.

## v0.1.1

- Split generation and model reload VRAM thresholds into two independent settings, each defaulting to `10240` MiB.
- Reject a threshold above the device's reported VRAM capacity before unloading the LLM.

## v0.1.0

- Initial release with `health` and `generate_image` over MCP stdio, ComfyUI workflow support, and llama.cpp model recovery.
