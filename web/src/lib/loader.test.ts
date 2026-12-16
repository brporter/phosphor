beforeEach(() => {
  vi.resetModules();
  vi.stubGlobal(
    "Go",
    class {
      importObject = {};
      run = vi.fn();
    },
  );
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => new Response()),
  );
  vi.spyOn(WebAssembly, "instantiateStreaming").mockResolvedValue({
    instance: {},
    module: {},
  } as WebAssembly.WebAssemblyInstantiatedSource);
});
afterEach(() => {
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  document.querySelector('script[src="/wasm_exec.js"]')?.remove();
});

it("installs one loader and shares concurrent requests", async () => {
  const { loadSSH } = await import("./wasm");
  vi.stubGlobal("phosphorSSH", {});
  const first = loadSSH();
  expect(loadSSH()).toBe(first);
  document.querySelector('script[src="/wasm_exec.js"]')!.dispatchEvent(new Event("load"));
  await expect(first).resolves.toHaveProperty("connect");
  expect(fetch).toHaveBeenCalledOnce();
});

it("rejects a script error", async () => {
  const { loadSSH } = await import("./wasm");
  const pending = loadSSH();
  document.querySelector('script[src="/wasm_exec.js"]')!.dispatchEvent(new Event("error"));
  await expect(pending).rejects.toThrow("failed to load");
});

it("times out if a previously loaded script does not register", async () => {
  const { loadSSH } = await import("./wasm");
  vi.useFakeTimers();
  const script = document.createElement("script");
  script.src = "/wasm_exec.js";
  document.head.append(script);
  const pending = expect(loadSSH()).rejects.toThrow("did not initialize");
  await vi.runAllTimersAsync();
  await pending;
});
