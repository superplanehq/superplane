import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import React from "react";
import { beforeAll, beforeEach, describe, expect, it, vi } from "bun:test";
import { useQueries } from "@tanstack/react-query";
import type { ConfigurationField, SuperplaneSecretsSecret } from "@/api-client";
import { useSecrets } from "@/hooks/useSecrets";
import { SecretKeyFieldRenderer, type SecretKeyRefValue } from "./SecretKeyFieldRenderer";
import { SensitiveSecretKeyField } from "./SensitiveSecretKeyField";

vi.mock("@tanstack/react-query", () => ({
  useQueries: vi.fn(),
}));

vi.mock("@/hooks/useSecrets", () => ({
  useSecrets: vi.fn(),
  secretKeys: {
    detail: vi.fn((domainId: string, domainType: string, secretRef: string) => [domainId, domainType, secretRef]),
  },
}));

function createMockSecrets(): SuperplaneSecretsSecret[] {
  return [
    {
      metadata: { id: "1", name: "secret-1" },
      spec: {
        local: {
          data: {
            "api-token": "ghp_xxxxxxxxxxxxxxxxxxxx",
          },
        },
      },
    },
    {
      metadata: { id: "2", name: "secret-2" },
      spec: {
        local: {
          data: {
            token: "smp_aaaaaaaaaaaaaaaaaaa",
          },
        },
      },
    },
  ];
}

function mockSecretQueries() {
  const secrets = createMockSecrets();

  vi.mocked(useSecrets).mockReturnValue({
    data: secrets,
    isLoading: false,
    error: null,
  } as unknown as ReturnType<typeof useSecrets>);

  vi.mocked(useQueries).mockReturnValue(
    secrets.map((secret) => ({
      data: secret,
      isLoading: false,
    })) as ReturnType<typeof useQueries>,
  );
}

function createField(): ConfigurationField {
  return {
    name: "passphrase",
    type: "secret-key",
    label: "Passphrase",
    placeholder: "Select credential",
  };
}

function ControlledSecretKeyFieldRenderer({ initialValue }: { initialValue: SecretKeyRefValue }) {
  const [value, setValue] = React.useState<SecretKeyRefValue>(initialValue);

  return (
    <SecretKeyFieldRenderer
      field={createField()}
      isRequired={false}
      value={value}
      onChange={setValue}
      organizationId="org-123"
    />
  );
}

describe("SecretKeyFieldRenderer", () => {
  beforeAll(() => {
    Element.prototype.hasPointerCapture ??= () => false;
    Element.prototype.setPointerCapture ??= () => {};
    Element.prototype.releasePointerCapture ??= () => {};
    Element.prototype.scrollIntoView ??= () => {};
  });

  beforeEach(() => {
    vi.clearAllMocks();
    mockSecretQueries();
  });

  it("renders None as a selected value for optional empty fields", () => {
    render(
      <SecretKeyFieldRenderer
        field={createField()}
        isRequired={false}
        value={undefined}
        onChange={() => {}}
        organizationId="org-123"
      />,
    );

    const trigger = screen.getByRole("combobox");

    expect(trigger).toHaveTextContent("None");
    expect(trigger).not.toHaveAttribute("data-placeholder");
  });

  it("keeps None styled as a selected value after clearing a credential", async () => {
    const user = userEvent.setup();

    render(<ControlledSecretKeyFieldRenderer initialValue={{ secret: "secret-1", key: "api-token" }} />);

    const trigger = screen.getByRole("combobox");
    expect(trigger).toHaveTextContent("secret-1 / api-token");

    await user.click(trigger);
    await user.click(await screen.findByText("None"));

    expect(screen.getByRole("combobox")).toHaveTextContent("None");
    expect(screen.getByRole("combobox")).not.toHaveAttribute("data-placeholder");
  });

  it("replaces a saved credential with a secret or expression and can clear it", async () => {
    const user = userEvent.setup();
    const saved = { "$superplane.keep": "field:saved" };
    const changes = vi.fn();
    function Editor() {
      const [value, setValue] = React.useState<unknown>(saved);
      return (
        <SensitiveSecretKeyField
          field={{ ...createField(), sensitive: true }}
          value={value}
          savedValue={saved}
          organizationId="org-123"
          isRequired={false}
          allowExpressions
          onChange={(next) => {
            changes(next);
            setValue(next);
          }}
        />
      );
    }
    render(<Editor />);
    await user.click(screen.getByRole("combobox"));
    await user.click(await screen.findByText("secret-1 / api-token"));
    expect(changes).toHaveBeenLastCalledWith({ secret: "secret-1", key: "api-token" });
    await user.click(screen.getByRole("button", { name: "Keep saved value" }));
    expect(changes).toHaveBeenLastCalledWith(saved);
    await user.click(screen.getByRole("button", { name: "Use expression" }));
    const expression = screen.getByRole("textbox", { name: "Passphrase expression" });
    await user.paste("plain text");
    await user.tab();
    expect(changes).toHaveBeenLastCalledWith(saved);
    await user.click(expression);
    await user.clear(expression);
    await user.paste("{{ root().data.token }}");
    await user.tab();
    expect(changes).toHaveBeenLastCalledWith("{{ root().data.token }}");
    await user.click(screen.getByRole("button", { name: "Clear value" }));
    expect(changes).toHaveBeenLastCalledWith(null);
  });

  it("can explicitly clear an optional credential with no saved override", async () => {
    const user = userEvent.setup();
    const changes = vi.fn();
    render(
      <SensitiveSecretKeyField
        field={{ name: "bearerToken", label: "Bearer Token", type: "secret-key", sensitive: true, togglable: true }}
        value={undefined}
        savedValue={undefined}
        organizationId="org-123"
        isRequired={false}
        onChange={changes}
      />,
    );

    expect(changes).not.toHaveBeenCalled();
    await user.click(screen.getByRole("button", { name: "Clear value" }));
    expect(changes).toHaveBeenCalledWith(null);
  });
});
