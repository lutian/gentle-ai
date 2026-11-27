import { expect, test } from "@playwright/test";

test("submitting the form adds the name at the end of the list", async ({ page }) => {
  await page.goto("/");
  for (const name of ["Ada", "Grace"]) {
    await page.getByTestId("name-input").fill(name);
    await page.getByTestId("add-button").click();
  }
  await expect(page.getByTestId("names-list").getByRole("listitem")).toHaveText(["Ada", "Grace"]);
});
