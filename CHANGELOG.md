# Changelog

## v0.1.2

- Added non-blocking GPU file locking before the ComfyUI queue check. The lock remains held through the LLM recovery attempt. Contention returns `Generator is busy`, and a system lock error stops the call before any backend request.
- Added optional `COMFY_MCP_GPU_LOCK_ID`, defaulting to `default`. The lock coordinates instances under one OS account that use the same key. Direct ComfyUI requests and other accounts or machines are outside its scope.
- The OS releases the lock on process exit. The lock file stays in place, and a forcibly terminated process may leave the LLM unloaded.
- Added tests with two independent MCP processes against shared HTTP stubs. Windows x64 was tested natively. macOS ARM64 was cross-compiled on Windows, including the test binary, and native execution on a Mac has not been verified.

## v0.1.1

- Split generation and model reload VRAM thresholds into two independent settings, each defaulting to `10240` MiB.
- Reject a threshold above the device's reported VRAM capacity before unloading the LLM.

## v0.1.0

- Initial release with `health` and `generate_image` over MCP stdio, ComfyUI workflow support, and llama.cpp model recovery.
