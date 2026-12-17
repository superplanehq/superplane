export function SubscriptionPreview({ automations }: { automations?: string[] }) {
  return (
    <div className="space-y-1 text-sm">
      <p className="font-medium">Affected automations</p>
      {automations?.length ? (
        <ul className="list-disc space-y-1 pl-5 text-muted-foreground">
          {automations.map((name, index) => (
            <li key={`${name}-${index}`}>{name}</li>
          ))}
        </ul>
      ) : (
        <p className="text-muted-foreground">New workspace automations will use Grok Build.</p>
      )}
      <p className="text-muted-foreground">Active runs keep their current model source.</p>
    </div>
  );
}
