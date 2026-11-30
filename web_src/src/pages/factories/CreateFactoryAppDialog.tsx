import { useFactoryConfigurationPolicy } from "@/hooks/useFactoryConfigurationPolicy";
import { FactoryConfigurationNotice } from "./components/FactoryConfigurationNotice";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { LoadingButton } from "@/components/ui/loading-button";
import { Textarea } from "@/components/ui/textarea";
import { getApiErrorMessage } from "@/lib/errors";
import { showErrorToast } from "@/lib/toast";
import { useEffect, useState } from "react";

const MAX_NAME_LENGTH = 128;
const MAX_DESCRIPTION_LENGTH = 500;

interface CreateFactoryAppDialogProps {
  open: boolean;
  isSaving: boolean;
  onClose: () => void;
  onCreate: (input: { name: string; description: string }) => Promise<void>;
  showDescription?: boolean;
}

export function CreateFactoryAppDialog({
  open,
  isSaving,
  onClose,
  onCreate,
  showDescription = true,
}: CreateFactoryAppDialogProps) {
  const { isManaged } = useFactoryConfigurationPolicy();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [nameError, setNameError] = useState("");

  useEffect(() => {
    if (open) {
      setName("");
      setDescription("");
      setNameError("");
    }
  }, [open]);

  const handleClose = () => {
    if (isSaving) {
      return;
    }
    onClose();
  };

  const handleCreate = async () => {
    if (isManaged) return;
    const trimmedName = name.trim();
    if (!trimmedName) {
      setNameError("Name is required");
      return;
    }

    try {
      await onCreate({
        name: trimmedName,
        description: description.trim(),
      });
    } catch (error) {
      const message = getApiErrorMessage(error, "Failed to create automation");
      showErrorToast(message);
      if (message.toLowerCase().includes("already") || message.toLowerCase().includes("exists")) {
        setNameError("An automation with this name already exists");
      }
    }
  };

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) {
          handleClose();
        }
      }}
    >
      <DialogContent showCloseButton={false} className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Create automation</DialogTitle>
        </DialogHeader>

        <FactoryConfigurationNotice />
        <fieldset disabled={isManaged} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="factory-app-name-input">Name</Label>
            <Input
              id="factory-app-name-input"
              data-testid="factory-app-name-input"
              value={name}
              onChange={(event) => {
                if (event.target.value.length <= MAX_NAME_LENGTH) {
                  setName(event.target.value);
                }
                if (nameError) {
                  setNameError("");
                }
              }}
              maxLength={MAX_NAME_LENGTH}
              autoFocus
            />
            {nameError ? <p className="text-xs text-red-600">{nameError}</p> : null}
          </div>

          {showDescription ? (
            <div className="space-y-2">
              <Label htmlFor="factory-app-description-input">Description</Label>
              <Textarea
                id="factory-app-description-input"
                value={description}
                onChange={(event) => {
                  if (event.target.value.length <= MAX_DESCRIPTION_LENGTH) {
                    setDescription(event.target.value);
                  }
                }}
                maxLength={MAX_DESCRIPTION_LENGTH}
                rows={3}
              />
            </div>
          ) : null}
        </fieldset>

        <DialogFooter className="flex-row justify-start gap-3 sm:justify-start">
          <LoadingButton
            onClick={() => void handleCreate()}
            disabled={isManaged || !name.trim()}
            loading={isSaving}
            loadingText="Creating..."
            data-testid="factory-app-create-button"
          >
            Create
          </LoadingButton>
          <Button type="button" variant="outline" onClick={handleClose} disabled={isSaving}>
            Cancel
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
