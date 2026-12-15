import { expect, test } from "vitest";
import { normalizePhone } from "./phone.ts";

// The same cases as internal/pairing/pairing_test.go's TestNormalizePhone.
test("normalizePhone reads numbers the way people type them", () => {
  const ok: Record<string, string> = {
    "0851-2345-6789": "6285123456789",
    "0851 2345 6789": "6285123456789",
    "+62 851 2345 6789": "6285123456789",
    "+62 (851) 2345.6789": "6285123456789",
    "6285123456789": "6285123456789",
    "851 2345 6789": "6285123456789",
    "0062 851 2345 6789": "6285123456789",
    "+852 9123 4567": "85291234567",
    "  0812345678 ": "62812345678",
  };
  for (const [input, want] of Object.entries(ok)) expect(normalizePhone(input), input).toBe(want);
  for (const input of ["", "0", "08123", "+0851 2345 6789", "0851-2345-678x", "62 851 2345 6789 0123", "phone"]) {
    expect(normalizePhone(input), input).toBeNull();
  }
});
