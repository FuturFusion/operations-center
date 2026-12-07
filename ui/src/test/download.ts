import { onTestFinished, vi } from "vitest";

// stubDownloads records the names of downloaded files, jsdom lacks object URLs and link navigation.
export const stubDownloads = () => {
  const downloads: string[] = [];
  const { createObjectURL, revokeObjectURL } = URL;

  URL.createObjectURL = () => "blob:download";
  URL.revokeObjectURL = () => {};
  onTestFinished(() => {
    URL.createObjectURL = createObjectURL;
    URL.revokeObjectURL = revokeObjectURL;
  });

  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (
    this: HTMLAnchorElement,
  ) {
    downloads.push(this.download);
  });

  return downloads;
};
