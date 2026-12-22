import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle, DialogTrigger } from "@/components/ui/dialog";
import { useState, type ReactElement } from "react";

interface WorkOrderImageArtifactDialogProps {
  title: string;
  src: string;
  trigger: ReactElement;
}

export function WorkOrderImageArtifactDialog({ title, src, trigger }: WorkOrderImageArtifactDialogProps) {
  const [previewSession, setPreviewSession] = useState(0);

  return (
    <Dialog onOpenChange={(open) => open && setPreviewSession((session) => session + 1)}>
      <DialogTrigger asChild>{trigger}</DialogTrigger>
      <DialogContent size="large" className="w-[calc(100%-2rem)] max-w-4xl text-left">
        <DialogTitle className="truncate pr-5" title={title}>
          {title}
        </DialogTitle>
        <ArtifactImage key={`${previewSession}:${src}`} src={src} title={title} />
      </DialogContent>
    </Dialog>
  );
}

function ArtifactImage({ src, title }: { src: string; title: string }) {
  const [failed, setFailed] = useState(false);

  if (failed) {
    return (
      <div className="flex flex-col items-center gap-3 py-2 text-center">
        <p role="alert" className="text-sm text-muted-foreground">
          Could not load the image.
        </p>
        <Button type="button" variant="outline" size="sm" onClick={() => setFailed(false)}>
          Try again
        </Button>
      </div>
    );
  }

  return (
    <img
      src={src}
      alt={title}
      referrerPolicy="no-referrer"
      onError={() => setFailed(true)}
      className="mx-auto h-auto max-h-[calc(100dvh-8rem)] w-auto max-w-full object-contain"
    />
  );
}
