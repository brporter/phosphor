import { fireEvent, render, screen } from "@testing-library/react";
import { AuthModal } from "./AuthModal";
import { ProviderButtons } from "./ProviderButtons";

it("routes provider selections and password prompt responses", () => {
  const respond = vi.fn();
  const view = render(<ProviderButtons providers={["google"]} login={respond} />);
  fireEvent.click(screen.getByRole("button"));
  expect(respond).toHaveBeenCalledWith("google");
  view.rerender(<AuthModal request={{ kind: "password", respond }} />);
  fireEvent.change(view.container.querySelector("input")!, { target: { value: "test" } });
  fireEvent.click(screen.getByText("[submit]"));
  fireEvent.click(screen.getByText("[cancel]"));
  expect(respond.mock.calls.slice(1)).toEqual([["test"], [null]]);
});

it("keeps challenge answers ordered", () => {
  const respond = vi.fn();
  const view = render(
    <AuthModal
      request={{
        kind: "keyboard-interactive",
        name: "example",
        instruction: "Respond",
        questions: ["A", "B"],
        respond,
      }}
    />,
  );
  view.container.querySelectorAll("input").forEach((input, i) => {
    fireEvent.change(input, { target: { value: String(i) } });
  });
  fireEvent.click(screen.getByText("[submit]"));
  fireEvent.click(screen.getByText("[cancel]"));
  expect(respond.mock.calls).toEqual([[["0", "1"]], [null]]);
});

it("passes host key decisions through", () => {
  const respond = vi.fn();
  render(
    <AuthModal
      request={{
        kind: "hostkey",
        fingerprint: "sample",
        keyType: "example",
        known: false,
        respond,
      }}
    />,
  );
  for (const button of screen.getAllByRole("button")) fireEvent.click(button);
  expect(respond.mock.calls).toEqual([[false], [true]]);
});
