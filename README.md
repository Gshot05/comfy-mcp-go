# comfy-mcp-go

A local Go MCP server for ComfyUI image generation in OpenCode. It frees VRAM for generation and reloads the llama.cpp model afterward. The server also works with other MCP clients that support stdio.

## Quick Start

Build the server in PowerShell from the repository root. The project uses Go 1.26.12 and MCP Go SDK v1.9.1.

```powershell
$env:GOTOOLCHAIN = 'go1.26.12'
go build -o comfy-mcp-go.exe .
```

Configure your MCP client to launch the executable as a local stdio server. With the generation settings unset, the `health` tool returns `{"status":"ok","version":"0.1.0"}`.

## Set Up Image Generation

- Start ComfyUI and llama.cpp in router mode. The example uses `127.0.0.1:8188` for ComfyUI and `127.0.0.1:8080` for the router.
- Prepare a ComfyUI workflow exported in API format. It must contain nodes `7` (`SaveImage`), `10` and `11` (`CLIPTextEncode` for the positive and negative prompts), `12` (`KSampler`), and `13` (`EmptyLatentImage`). Supply your own workflow and models.
- Use the exact model ID from the router's `GET /models` response and the actual `output` directory of your ComfyUI installation.

Set all five environment variables to enable `generate_image`:

| Variable | Purpose |
| --- | --- |
| `COMFY_MCP_COMFY_URL` | ComfyUI base HTTP URL. |
| `COMFY_MCP_LLAMA_URL` | llama.cpp router base HTTP URL. |
| `COMFY_MCP_MODEL_ID` | ID of the model the server can temporarily unload. |
| `COMFY_MCP_WORKFLOW` | Path to the API-format workflow JSON file. |
| `COMFY_MCP_OUTPUT_DIR` | Directory where ComfyUI saves the generated images. |

The server checks that the ComfyUI queue is idle and waits for at least 10 GiB of free VRAM on the first device. If the llama.cpp model was loaded, the server unloads it before generation and attempts to reload it afterward, including after errors or cancellation. Recovery has its own timeout. The server accepts one generation at a time per process. When testing multiple MCP servers on the same GPU, run their generations one at a time.

## Connect to OpenCode 2

Add `comfy-go` under `mcp.servers` in your project configuration. Replace the example paths and model ID with your own.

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
          "COMFY_MCP_OUTPUT_DIR": "C:/path/to/ComfyUI/output"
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
