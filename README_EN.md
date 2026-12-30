# LAN LLM Bridge

English | [简体中文](./README.md)

Securely expose your locally hosted LLMs over your **local Wi-Fi / LAN** as an OpenAI-compatible API for mobile AI apps (Chatbox, NextChat, Cherry Studio, OpenCat, PocketPal, etc.) — packaged as a **single beginner-friendly executable**.

## Key Features

- **Single Binary, Zero Runtime Dependencies**: Web console and mobile setup page are embedded into one executable (~15 MB). Double-click to open the local dashboard.
- **Built-in `llama.cpp` One-Click Manager (Plan A + B)**:
  - **One-click official download**: Detects local GPU and downloads official prebuilt archives directly from `ggml-org/llama.cpp` GitHub Releases with progress bar & Zip-Slip-safe extraction (Vulkan universal ~40 MB, NVIDIA CUDA, or CPU).
  - **Manual fallback**: Open `runtime/llama.cpp` in one click to drop binaries manually.
- **Local Model Path Management & Advanced Acceleration**:
  - Browse/add folders containing `.gguf` files (or Ollama directories), inspect file size & VRAM fit hints, launch/stop `llama-server` directly from the browser, and automatically release VRAM on exit.
  - Supports up to `65536` context, **MoE Tiered Cache (`--moe-cache-fit`)**, **MTP Speculative Decoding (`--spec-type draft-mtp`)**, **KV Cache Quantization (`q8_0`/`q4_0` + FlashAttention)**, **Single-Slot VRAM Saver (`-np 1`)**, independent PLE shards (`--ple`), and custom extra flags (e.g., `--lora`).
- **QR Code Pairing & Coding Agent Ready**:
  - Displays a 10-minute pairing QR code on desktop for one-tap mobile setup and live connection testing.
  - Transparently proxies `/v1/*` (`/v1/chat/completions`, `/v1/responses`, `/v1/messages`) with SSE streaming, WebSocket upgrade passthrough, Anthropic headers (`x-api-key`, `anthropic-version`, `anthropic-beta`), and an optional **Model Override** selector so clients requesting fixed model IDs never hit 404.
- **Secure by Default**:
  - Gateway allows only private LAN IPs (with optional Tailscale `100.64.0.0/10` toggle) and enforces API Key authentication (`Bearer` or `x-api-key`).
  - Admin console listens strictly on `127.0.0.1` so other devices on the Wi-Fi cannot access settings or keys.
- **Multi-Backend Support**: Works with built-in `llama.cpp`, **Strata**, **Ollama**, **LM Studio**, or any OpenAI/Anthropic-compatible local server.

## Quick Start

1. Download and run `lan-llm-bridge` (the console opens automatically at `http://127.0.0.1:8788`).
2. Either click **One-Click Download Official Engine** in the console (to run local `.gguf` models directly) or select the **Ollama / LM Studio** backend preset.
3. Click **Browse Folder** to add your `.gguf` model directory and click **Start Model**.
4. Connect your phone to the same Wi-Fi, scan the QR code, copy the API URL & Key into your mobile AI client (OpenAI-compatible provider), and start chatting.

## Build from Source

Requires Go 1.22+:

```bash
go test -v ./...
go build -o lan-llm-bridge .
```

## License, Third-Party Notices & Disclaimers

- **Non-Commercial License**: Licensed under the **[PolyForm Noncommercial License 1.0.0](./LICENSE)**.
  - Free for personal use, learning, research, and non-commercial projects.
  - **Commercial use is prohibited** (including paid redistribution, commercial bundling, or offering paid services) without prior written permission from the author.
- See **[THIRD_PARTY_NOTICES.md](./THIRD_PARTY_NOTICES.md)** for bundled dependency licenses (`github.com/skip2/go-qrcode`, Go runtime), external optional runtime notices (`llama.cpp`, NVIDIA CUDA EULA), safety disclaimers, and trademark notices.
- This repository does **not** bundle or redistribute `llama.cpp`, NVIDIA CUDA runtime DLLs, or model weight files.
