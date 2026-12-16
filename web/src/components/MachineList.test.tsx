import { act, fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { MachineList } from "./MachineList";
import { SettingsPage } from "./SettingsPage";
import { fetchSSHInfo, renameMachine } from "../lib/machines";

const getToken = () => "session";
vi.mock("../auth/useAuth", () => ({ useAuth: () => ({ getToken }) }));

const request = vi.fn();
beforeEach(() => vi.stubGlobal("fetch", request.mockReset()));
afterEach(() => {
  vi.unstubAllGlobals();
  vi.useRealTimers();
});
function list() {
  return render(
    <MemoryRouter>
      <Routes>
        <Route path="/" element={<MachineList />} />
        <Route path="/machine/5" element={<div>Terminal</div>} />
      </Routes>
    </MemoryRouter>,
  );
}

it("recovers from a polling error and stops polling on unmount", async () => {
  vi.useFakeTimers();
  request
    .mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json([]));
  const view = list();
  expect(screen.getByText(/Loading machines/)).toBeInTheDocument();
  await act(() => vi.advanceTimersByTimeAsync(1));
  expect(screen.getByText(/Error: Failed to fetch machines: 503/)).toBeInTheDocument();
  await act(() => vi.advanceTimersByTimeAsync(5000));
  expect(screen.getByText(/No machines yet/)).toBeInTheDocument();
  view.unmount();
  await vi.advanceTimersByTimeAsync(5000);
  expect(request).toHaveBeenCalledTimes(2);
});

it("shows elapsed times and opens only online machines", async () => {
  const times = [null, 0, 4, 120, 1440, 1500];
  request.mockResolvedValueOnce(
    Response.json(
      times.map((minutes, i) => ({
        id: String(i),
        name: "Host " + i,
        online: i === 5,
        last_seen_at: minutes === null ? null : new Date(Date.now() - 60000 * minutes),
      })),
    ),
  );
  list();
  fireEvent.click(await screen.findByText("Host 0"));
  for (const text of [
    "never connected",
    "seen just now",
    "seen 4m ago",
    "seen 2h ago",
    "seen 1d ago",
    "online now",
  ]) {
    expect(screen.getByText(text)).toBeInTheDocument();
  }
  fireEvent.click(screen.getByText("[connect]"));
  expect(screen.getByText("Terminal")).toBeInTheDocument();
});

it.each([204, 404])("refreshes after confirming removal (%i)", async (status) => {
  request
    .mockResolvedValueOnce(Response.json([{ id: "id", name: "work" }]))
    .mockResolvedValueOnce(new Response(null, { status }))
    .mockResolvedValueOnce(Response.json([]));
  list();
  const remove = await screen.findByText("[remove]");
  fireEvent.click(remove);
  fireEvent.click(screen.getByText("[cancel]"));
  fireEvent.click(remove);
  fireEvent.click(document.querySelector(".modal-overlay")!);
  expect(request).toHaveBeenCalledTimes(1);
  fireEvent.click(remove);
  fireEvent.click(screen.getByText("[remove machine]"));
  expect(await screen.findByText(/No machines yet/)).toBeInTheDocument();
  expect(request.mock.calls[1]).toMatchObject([
    "/api/machines/id",
    {
      method: "DELETE",
      headers: { Authorization: "Bearer session" },
    },
  ]);
});

it("checks rename and connection metadata responses", async () => {
  request
    .mockResolvedValueOnce(Response.json({ name: "desk" }))
    .mockResolvedValueOnce(Response.json({ addr: "example.test" }))
    .mockResolvedValueOnce(new Response(null, { status: 403 }))
    .mockResolvedValueOnce(new Response(null, { status: 404 }));
  expect(await renameMachine("id", "desk", "session")).toEqual({ name: "desk" });
  expect(request.mock.calls[0][1].body).toBe('{"name":"desk"}');
  expect(await fetchSSHInfo(null)).toEqual({ addr: "example.test" });
  expect(request.mock.calls[1][1].headers).not.toHaveProperty("Authorization");
  await expect(renameMachine("id", "new", null)).rejects.toThrow("403");
  await expect(fetchSSHInfo(null)).rejects.toThrow("404");
});

it("retries generation and copies only the returned key", async () => {
  const writeText = vi.fn();
  vi.stubGlobal("navigator", { clipboard: { writeText } });
  request
    .mockRejectedValueOnce(new Error("offline"))
    .mockResolvedValueOnce(Response.json({ api_key: "sample", key_id: "first" }));
  render(<SettingsPage />);
  const button = screen.getByText("[generate API key]");
  fireEvent.click(button);
  expect(await screen.findByText(/offline/)).toBeInTheDocument();
  fireEvent.click(button);
  fireEvent.click(await screen.findByText("[copy to clipboard]"));
  expect(writeText).toHaveBeenCalledWith("sample");
});
