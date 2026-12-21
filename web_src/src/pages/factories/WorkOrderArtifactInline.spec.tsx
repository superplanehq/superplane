import { fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { describe, expect, it } from "bun:test";

import { WorkOrderArtifactInline } from "./WorkOrderArtifactInline";

function renderedIcon() {
  const svg = document.querySelector("svg");
  expect(svg).toBeTruthy();
  return svg!;
}

describe("WorkOrderArtifactInline", () => {
  it("renders a branch artifact with a url as a clickable link", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "branch-with-url",
          type: "TYPE_BRANCH",
          data: {
            name: "feature/refund-retry",
            url: "https://github.com/example/repo/tree/feature/refund-retry",
          },
        }}
      />,
    );

    const link = screen.getByRole("link");
    expect(link).toHaveAttribute("href", "https://github.com/example/repo/tree/feature/refund-retry");
    expect(link).toHaveTextContent("feature/refund-retry");
    expect(link).toHaveAttribute("target", "_blank");
    expect(link).toHaveAttribute("rel", "noopener noreferrer");
  });

  it("links a branch stored with a repository but no url", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "branch-from-repository",
          type: "TYPE_BRANCH",
          data: { name: "feature/refund-retry", repository: "example/repo" },
        }}
      />,
    );

    const link = screen.getByRole("link");
    expect(link).toHaveAttribute("href", "https://github.com/example/repo/tree/feature/refund-retry");
    expect(link).toHaveAttribute("target", "_blank");
  });

  it("renders a branch artifact with neither url nor repository as plain text", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "branch-without-url",
          type: "TYPE_BRANCH",
          data: { name: "feature/refund-retry" },
        }}
      />,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("feature/refund-retry")).toBeInTheDocument();
  });

  it("caps a long branch name at 25 letters and keeps the full name in the tooltip", () => {
    const name = "fix/bug-not-getting-notified-for-status-change-when-reopened";
    render(<WorkOrderArtifactInline artifact={{ id: "branch-long", type: "TYPE_BRANCH", data: { name } }} />);

    const label = screen.getByText("fix/bug-not-getting-notif…");
    expect(label).toBeInTheDocument();
    expect(label).toHaveAttribute("title", name);
  });
});

describe("WorkOrderArtifactInline (branch icon)", () => {
  it("renders a branch artifact muted", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{ id: "branch-1", type: "TYPE_BRANCH", data: { name: "feature/refund-retry" } }}
      />,
    );
    const svg = screen.getByText("feature/refund-retry").parentElement?.querySelector("svg");
    expect(svg).toHaveClass("text-muted-foreground");
  });
});

describe("WorkOrderArtifactInline (link artifacts)", () => {
  it("renders a link artifact with a url as a clickable link, titled from data.title", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "link-with-title",
          type: "TYPE_LINK",
          data: {
            url: "https://preview.example.com/pr-42",
            title: "Preview",
          },
        }}
      />,
    );

    const link = screen.getByRole("link");
    expect(link).toHaveAttribute("href", "https://preview.example.com/pr-42");
    expect(link).toHaveTextContent("Preview");
    expect(renderedIcon()).toHaveClass("text-muted-foreground");
  });

  it("falls back to a compact url label when a link artifact has no title", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "link-without-title",
          type: "TYPE_LINK",
          data: { url: "https://preview.example.com/pr-42" },
        }}
      />,
    );

    const link = screen.getByRole("link");
    expect(link).toHaveTextContent("pr-42");
  });

  it("renders a link artifact without a url as plain text, not a link", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "link-without-url",
          type: "TYPE_LINK",
          data: { title: "Preview" },
        }}
      />,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("Preview")).toBeInTheDocument();
  });
});

describe("WorkOrderArtifactInline (file artifacts)", () => {
  const screenshotUrl = "https://app.example/api/v1/public/artifacts/capability/checkout.png";
  const screenshot = {
    type: "TYPE_FILE",
    data: { title: "Checkout screen", contentType: "image/png", url: screenshotUrl },
  };

  it("previews an uploaded screenshot in a dialog and restores focus after dismissal", async () => {
    render(<WorkOrderArtifactInline artifact={screenshot} />);

    const trigger = screen.getByRole("button", { name: "Checkout screen" });
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    fireEvent.click(trigger);

    const dialog = screen.getByRole("dialog", { name: "Checkout screen" });
    expect(within(dialog).getByRole("img", { name: "Checkout screen" })).toHaveAttribute("src", screenshotUrl);
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    await waitFor(() => expect(trigger).toHaveFocus());
  });

  it("lets users retry a failed image and starts fresh on reopening", () => {
    render(<WorkOrderArtifactInline artifact={screenshot} />);
    const trigger = screen.getByRole("button", { name: "Checkout screen" });
    fireEvent.click(trigger);

    fireEvent.error(screen.getByRole("img", { name: "Checkout screen" }));
    expect(screen.getByRole("alert")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    const retryImage = screen.getByRole("img", { name: "Checkout screen" });
    expect(retryImage).toHaveAttribute("src", screenshotUrl);

    fireEvent.error(retryImage);
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    fireEvent.click(trigger);
    expect(screen.getByRole("img", { name: "Checkout screen" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });

  it.each([undefined, "javascript:alert(1)"])("shows an image with URL %s as plain text", (url) => {
    render(<WorkOrderArtifactInline artifact={{ ...screenshot, data: { ...screenshot.data, url } }} />);

    expect(screen.getByText("Checkout screen")).toBeInTheDocument();
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.queryByRole("img")).not.toBeInTheDocument();
  });

  it("keeps a non-image file and an ordinary link to an image as external links", () => {
    const videoUrl = "https://app.example/demo.webm";
    render(
      <>
        <WorkOrderArtifactInline
          artifact={{ type: "TYPE_FILE", data: { filename: "demo.webm", contentType: "video/webm", url: videoUrl } }}
        />
        <WorkOrderArtifactInline artifact={{ ...screenshot, type: "TYPE_LINK" }} />
      </>,
    );

    const video = screen.getByRole("link", { name: "demo.webm" });
    expect(video).toHaveAttribute("href", videoUrl);
    expect(video).toHaveAttribute("target", "_blank");
    const imageLink = screen.getByRole("link", { name: "Checkout screen" });
    expect(imageLink).toHaveAttribute("href", screenshotUrl);
    expect(imageLink).toHaveAttribute("target", "_blank");
  });

  it("renders an unsafe uploaded file URL as plain text", () => {
    render(
      <WorkOrderArtifactInline
        artifact={{
          id: "file-2",
          type: "TYPE_FILE",
          data: { filename: "demo.webm", contentType: "video/webm", url: "javascript:alert(1)" },
        }}
      />,
    );

    expect(screen.queryByRole("link")).not.toBeInTheDocument();
    expect(screen.getByText("demo.webm")).toBeInTheDocument();
  });
});
