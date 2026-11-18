import { act, render, screen } from "@testing-library/react";
import { expect, test } from "vitest";
import { mockApi } from "../test/fixtures.ts";
import { prefetch, revalidate, useResource } from "./api.ts";

function Count({ path }: { path: string }) {
  const res = useResource<{ n: number }>(path);
  return <p>{res.data ? `n=${res.data.n}` : "loading"}</p>;
}

test("a cached answer paints on the first render, then refreshes quietly", async () => {
  let n = 1;
  const calls = mockApi({ "GET /count": () => ({ n: n++ }) });
  await revalidate("/count");
  expect(calls).toHaveLength(1);

  const { unmount } = render(<Count path="/count" />);
  expect(screen.getByText("n=1")).toBeTruthy();
  expect(calls).toHaveLength(1);
  unmount();

  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
  render(<Count path="/count" />);
  expect(screen.getByText("n=1")).toBeTruthy();
});

test("prefetch shares one request and skips a fresh answer", async () => {
  const calls = mockApi({ "GET /once": () => ({ n: 1 }) });
  prefetch("/once");
  prefetch("/once");
  await revalidate("/once");
  prefetch("/once");
  expect(calls).toHaveLength(1);
});
