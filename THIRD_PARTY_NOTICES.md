# Third-Party Notices & Legal Disclaimers

This project (`lan-llm-bridge`) is licensed under the **PolyForm Noncommercial License 1.0.0** (see [LICENSE](./LICENSE)) — **free for personal, study, research, and non-commercial use; commercial use is prohibited without separate written permission from the author**.

> Required Notice: Copyright (c) 2026 nanokaema0606-boop (https://github.com/nanokaema0606-boop/lan-llm-bridge)

---

## 1. Bundled Open-Source Dependencies

The compiled binary includes the following open-source components:

### 1.1 `github.com/skip2/go-qrcode`
- **Repository**: https://github.com/skip2/go-qrcode
- **Version**: `v0.0.0-20200617195104-da1b6568686e`
- **License**: MIT License

```text
Copyright (c) 2014 Tom Harwood

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE.
```

### 1.2 Go Standard Library & Runtime
- **Project**: https://go.dev
- **License**: BSD-3-Clause License

```text
Copyright (c) 2009 The Go Authors. All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.
   * Neither the name of Google Inc. nor the names of its
contributors may be used to endorse or promote products derived from
this software without specific prior written permission.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

---

## 2. Optional External Software (NOT Redistributed in This Repository)

`lan-llm-bridge` does **not** bundle, vendor, or redistribute any inference engines, proprietary GPU libraries, or model weight files. The following external tools may be installed separately by the user (either manually or via the console's direct download from official upstream release pages):

| External Software | License | Relationship |
|---|---|---|
| **llama.cpp** (`ggml-org/llama.cpp`) | MIT License (Windows prebuilt archives also include `libomp.dll` under Apache-2.0 with LLVM Exception) | Optional local inference backend launched as an external child process |
| **NVIDIA CUDA Runtime Libraries** (`cudart64_*.dll`, `cublas64_*.dll`, `cublasLt64_*.dll`) | Proprietary — NVIDIA CUDA EULA | Optional runtime libraries shipped in official `llama.cpp` CUDA release archives; **never bundled in this repository or its releases** |
| **Ollama** | MIT License | Optional external OpenAI-compatible HTTP backend |
| **LM Studio** | Proprietary (freeware) | Optional external OpenAI-compatible HTTP backend |
| **Strata** | Respective upstream license | Optional external OpenAI/Anthropic-compatible local HTTP backend |
| **Model Weights** (e.g., Qwen3 / Qwen4 GGUF) | Respective model licenses (e.g., Apache-2.0) | Supplied and managed solely by the user |

---

## 3. Disclaimers & Trademark Notice

1. **No Warranty / Content Responsibility**: This software is provided "AS IS" under the PolyForm Noncommercial License 1.0.0. It acts solely as a local LAN API gateway and process launcher. The authors do not host or provide any AI models and assume no responsibility for outputs generated by user-loaded models. Users must comply with applicable local laws and the license terms of any models or third-party runtimes they use.
2. **Non-Commercial Restriction**: Commercial use, paid redistribution, bundling into commercial products, or offering paid/commercial API services using this software is strictly prohibited without prior written permission from the author.
3. **Network Security**: By default, `lan-llm-bridge` restricts API traffic to private LAN IP ranges and requires an API key, while restricting the management console strictly to `127.0.0.1`. Do **not** expose unencrypted HTTP ports directly to the public internet. Keep `config.json` and your API key private. For remote access, use an encrypted virtual LAN such as Tailscale.
4. **Trademarks**: OpenAI, Anthropic, Claude, Codex, Ollama, LM Studio, Strata, llama.cpp, NVIDIA, CUDA, Vulkan, Tailscale, Qwen, DeepSeek, Chatbox, NextChat, Cherry Studio, OpenCat, and other product names mentioned in the documentation belong to their respective owners. This project is an independent project and is not affiliated with or endorsed by any of them.
