# comfy-mcp-go

A local Go MCP server for ComfyUI image generation in OpenCode. It frees VRAM for generation and reloads the llama.cpp model afterward. The server also works with other MCP clients that support stdio.

[Releases](https://github.com/Gshot05/comfy-mcp-go/releases) provide binaries for Windows x64 and macOS Apple Silicon, along with `SHA256SUMS.txt`.

A native macOS ARM64 build from the `v0.1.2` source passed testing on Apple Silicon with HTTP stubs. The downloadable macOS binary was cross-compiled on Windows. The native validation did not cover that downloaded binary, real image generation, or physical GPU resource management. See the [macOS validation record](CHANGELOG.md#macos-validation).

## Quick Start

Build the server in PowerShell from the repository root. The project uses Go 1.26.12 and MCP Go SDK v1.9.1.

```powershell
$env:GOTOOLCHAIN = 'go1.26.12'
go build -o comfy-mcp-go.exe .
```

Configure your MCP client to launch the executable as a local stdio server. With the generation settings unset, the `health` tool returns `{"status":"ok","version":"0.1.2"}`.

## Set Up Image Generation

- Start ComfyUI and llama.cpp in router mode. The example uses `127.0.0.1:8188` for ComfyUI and `127.0.0.1:8080` for the router.
- Prepare a ComfyUI workflow exported in API format. It must contain nodes `7` (`SaveImage`), `10` and `11` (`CLIPTextEncode` for the positive and negative prompts), `12` (`KSampler`), and `13` (`EmptyLatentImage`). Supply your own workflow and models.
- Use the exact model ID from the router's `GET /models` response and the actual `output` directory of your ComfyUI installation.

Set the first five environment variables to enable `generate_image`. The VRAM and GPU lock settings are optional:

| Variable | Purpose |
| --- | --- |
| `COMFY_MCP_COMFY_URL` | ComfyUI base HTTP URL. |
| `COMFY_MCP_LLAMA_URL` | llama.cpp router base HTTP URL. |
| `COMFY_MCP_MODEL_ID` | ID of the model the server can temporarily unload. |
| `COMFY_MCP_WORKFLOW` | Path to the API-format workflow JSON file. |
| `COMFY_MCP_OUTPUT_DIR` | Directory where ComfyUI saves the generated images. |
| `COMFY_MCP_GENERATION_MIN_FREE_VRAM_MIB` | Minimum free VRAM in MiB before submitting a ComfyUI prompt. Defaults to `10240`. |
| `COMFY_MCP_RELOAD_MIN_FREE_VRAM_MIB` | Minimum free VRAM in MiB before reloading the llama.cpp model. Defaults to `10240`. |
| `COMFY_MCP_GPU_LOCK_ID` | Shared lock key for a physical GPU. Defaults to `default`. |

Set both thresholds as positive integers in MiB, based on measurements for your workflow and model. Before unloading the model, the server compares the applicable thresholds with the total VRAM reported for the first ComfyUI device. If a threshold exceeds that capacity, the tool returns an error immediately. The reload threshold applies when the model starts loaded and must be restored.

The server checks that the ComfyUI queue is idle and waits for the generation threshold before submitting a prompt. It attempts to restore a previously loaded model after generation, including after errors or cancellation. Generation and recovery each have their own five-minute timeout.

### Shared GPU Lock

Instances running under the same OS account share a lock when they use the same key. For a single GPU, keep `default`. On a multi-GPU machine, use distinct keys for distinct GPUs and the same key in every instance that uses a given GPU. Keys contain 1 to 64 ASCII letters, digits, underscores, or hyphens and are case-insensitive.

The server acquires the OS file lock before checking the ComfyUI queue and holds it until the recovery attempt completes. If the lock is held, the tool returns `Generator is busy` without contacting ComfyUI or llama.cpp. A system error opening or locking the file fails the tool call.

The lock file stays in `comfy-mcp-go/locks` under the user's configuration directory (`%APPDATA%` on Windows and `~/Library/Application Support` on macOS). A leftover file is harmless. The OS releases the lock if the owning process exits. Forced termination can leave the model unloaded and requires a separate recovery step.

This protection covers cooperating Comfy MCP Go instances under one OS account. Set the same key manually across clients that use the same physical GPU, even if their backend URLs differ. Instances using different keys, direct requests to ComfyUI, older servers, other accounts, and other machines are outside its scope.

## Connect to OpenCode 2

Add `comfy-go` under `mcp.servers` in your project configuration. Replace the paths and model ID with your own. The example thresholds are illustrative. Use values measured for your machine and workflow.

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "comfy-go": {
        "type": "local",
        "command": ["C:/path/to/comfy-mcp-go/comfy-mcp-go.exe"],
        "codemode": false,
        "protocol": "legacy",
        "environment": {
          "COMFY_MCP_COMFY_URL": "http://127.0.0.1:8188",
          "COMFY_MCP_LLAMA_URL": "http://127.0.0.1:8080",
          "COMFY_MCP_MODEL_ID": "your-local-model-id",
          "COMFY_MCP_WORKFLOW": "C:/path/to/workflow-api.json",
          "COMFY_MCP_OUTPUT_DIR": "C:/path/to/ComfyUI/output",
          "COMFY_MCP_GENERATION_MIN_FREE_VRAM_MIB": "5120",
          "COMFY_MCP_RELOAD_MIN_FREE_VRAM_MIB": "4096"
        }
      }
    }
  }
}
```

```powershell
opencode reload
opencode mcp list
```

Once `comfy-go` shows as `connected`, ask OpenCode to generate an image. OpenCode exposes the tool as `comfy-go_generate_image`.

## `generate_image` Parameters

| Parameter | Accepted values | Default |
| --- | --- | --- |
| `prompt` | Text, 3 to 4000 characters | Required |
| `negative_prompt` | Text, up to 2000 characters | Built-in negative prompt |
| `width`, `height` | Integers from 512 to 1024, in multiples of 64 | `1024` |
| `steps` | Integer from 10 to 35 | `20` |
| `cfg` | Number from 3 to 10 | `6.5` |
| `seed` | Integer from 0 to 9007199254740991 | Random |

On success, the tool returns `status: success`, the absolute `path`, the generation parameters, and `elapsed_seconds`. The server reads the workflow on each call and applies changes in memory.

## Tests

```powershell
go test ./...
go vet ./...
```

The tests in `test/` use temporary loopback HTTP servers and exercise the full MCP call over stdio. They run without a GPU, model files, or running ComfyUI and llama.cpp instances.
The GPU lock tests use two independent MCP processes with the same key to check contention during generation and recovery, and reacquisition after success, failure, cancellation, or forced termination.
