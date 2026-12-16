import { act, screen } from "@testing-library/react";
import { createRoot } from "react-dom/client";
vi.mock("react-dom/client", { spy: true });

it("mounts the signed out home route", async () => {
  vi.stubGlobal(
    "fetch",
    vi.fn(async () => Response.json({ providers: ["google"] })),
  );
  const root = document.createElement("div");
  root.id = "root";
  document.body.appendChild(root);
  try {
    await act(async () => {
      await import("./main");
    });
    expect(screen.getAllByText(/sign in with Google/i).length).toBeGreaterThan(0);
  } finally {
    act(() => vi.mocked(createRoot).mock.results[0].value.unmount());
    root.remove();
    vi.unstubAllGlobals();
  }
});
