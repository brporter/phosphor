import { act, renderHook, waitFor } from "@testing-library/react";
import { useSSH, type UseSSHOptions } from "./useSSH";

vi.mock("../lib/wasm", () => ({
  loadSSH: vi.fn(),
}));

import { loadSSH } from "../lib/wasm";

const mockLoadSSH = vi.mocked(loadSSH);
const connect = vi.fn();
const handle = { write: vi.fn(), resize: vi.fn(), disconnect: vi.fn() };

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  connect.mockResolvedValue(handle);
  mockLoadSSH.mockResolvedValue({
    connect,
    generateKeypair: vi.fn(),
    publicKeyFromPem: vi.fn(),
  });
});

function baseOptions(overrides: Partial<UseSSHOptions> = {}): UseSSHOptions {
  return {
    machineId: "m-1",
    token: "tok",
    username: "ubuntu",
    key: null,
    connect: true,
    onData: vi.fn(),
    ...overrides,
  };
}

describe("useSSH", () => {
  it("forwards the session key PEM and passphrase to the WASM client", async () => {
    renderHook((props: UseSSHOptions) => useSSH(props), {
      initialProps: baseOptions({ key: { privateKeyPem: "PEM", passphrase: "secret" } }),
    });

    await waitFor(() => expect(connect).toHaveBeenCalled());
    expect(connect).toHaveBeenCalledWith(
      expect.objectContaining({
        username: "ubuntu",
        token: "tok",
        privateKey: "PEM",
        keyPassphrase: "secret",
      }),
    );
  });

  it("omits key material for password authentication", async () => {
    renderHook((props: UseSSHOptions) => useSSH(props), {
      initialProps: baseOptions({ key: null }),
    });

    await waitFor(() => expect(connect).toHaveBeenCalled());
    expect(connect).toHaveBeenCalledWith(
      expect.objectContaining({ privateKey: undefined, keyPassphrase: undefined }),
    );
  });

  it("does not reconnect when the key identity changes after the session starts", async () => {
    const { rerender } = renderHook((props: UseSSHOptions) => useSSH(props), {
      initialProps: baseOptions({ key: { privateKeyPem: "PEM" } }),
    });

    await waitFor(() => expect(connect).toHaveBeenCalledTimes(1));

    rerender(baseOptions({ key: { privateKeyPem: "PEM" } })); // new object, same content
    await new Promise((r) => setTimeout(r, 20));
    expect(connect).toHaveBeenCalledTimes(1);
  });

  it("reports connected once the WASM client resolves", async () => {
    const { result } = renderHook((props: UseSSHOptions) => useSSH(props), {
      initialProps: baseOptions(),
    });

    await waitFor(() => expect(result.current.connected).toBe(true));
    expect(result.current.error).toBeNull();
  });

  it("surfaces connect failures as error state", async () => {
    connect.mockRejectedValue(new Error("ssh handshake: auth failed"));
    const { result } = renderHook((props: UseSSHOptions) => useSSH(props), {
      initialProps: baseOptions(),
    });

    await waitFor(() => expect(result.current.error).toBe("ssh handshake: auth failed"));
    expect(result.current.connected).toBe(false);
  });
});

it("forwards terminal events and disconnects explicitly", async () => {
  const opts = baseOptions({ onClose: vi.fn() });
  const { result } = renderHook(() => useSSH(opts));
  await waitFor(() => expect(result.current.connected).toBe(true));
  const { callbacks } = connect.mock.calls[0][0];
  callbacks.onData(new Uint8Array([42]));
  expect(opts.onData).toHaveBeenCalledWith(new Uint8Array([42]));
  result.current.sendStdin("abc");
  result.current.sendResize(20, 30);
  expect(handle.write).toHaveBeenCalledWith("abc");
  expect(handle.resize).toHaveBeenCalledWith(20, 30);
  act(() => callbacks.onClose());
  expect(opts.onClose).toHaveBeenCalledOnce();
  act(() => result.current.disconnect());
  expect(handle.disconnect).toHaveBeenCalledOnce();
});

it("disconnects a late handle after unmount", async () => {
  let finish!: (value: typeof handle) => void;
  connect.mockReturnValueOnce(
    new Promise((resolve) => {
      finish = resolve;
    }),
  );
  const { unmount } = renderHook(() => useSSH(baseOptions()));
  await waitFor(() => expect(connect).toHaveBeenCalled());
  unmount();
  finish(handle);
  await waitFor(() => expect(handle.disconnect).toHaveBeenCalledOnce());
});

it("accepts or cancels prompts and remembers approved host keys", async () => {
  const { result } = renderHook(() => useSSH(baseOptions()));
  await waitFor(() => expect(result.current.connected).toBe(true));
  const { callbacks } = connect.mock.calls[0][0];
  for (const answer of ["value", null]) {
    let pending!: Promise<unknown>;
    act(() => {
      pending = callbacks.onPassword();
    });
    const request = result.current.authRequest;
    if (request?.kind !== "password") throw Error("missing prompt");
    act(() => request.respond(answer));
    if (answer) await expect(pending).resolves.toBe(answer);
    else await expect(pending).rejects.toThrow("cancelled");
    act(() => {
      pending = callbacks.onKeyboardInteractive("login", "respond", ["code"]);
    });
    const questions = result.current.authRequest;
    if (questions?.kind !== "keyboard-interactive") throw Error("missing challenge");
    act(() => questions.respond(answer ? [answer] : null));
    if (answer) await expect(pending).resolves.toEqual([answer]);
    else await expect(pending).rejects.toThrow("cancelled");
  }
  let decision!: Promise<boolean>;
  act(() => {
    decision = callbacks.onHostKey("abc", "ed25519");
  });
  const key = result.current.authRequest;
  if (key?.kind !== "hostkey") throw Error("missing verification");
  act(() => key.respond(true));
  await expect(decision).resolves.toBe(true);
  await expect(callbacks.onHostKey("abc", "ed25519")).resolves.toBe(true);
  expect(result.current.authRequest).toBeNull();
  const { clearHostKeyPin, getHostKeyPin } = await import("../lib/keys");
  clearHostKeyPin("m-1");
  expect(getHostKeyPin("m-1")).toBeNull();
});
