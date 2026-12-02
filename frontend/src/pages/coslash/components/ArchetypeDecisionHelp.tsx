import { useRef } from 'react';
import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  DialogTrigger,
} from '@/components/ui/dialog';

export type ArchetypeHelpActions = {
  onSettings?: () => void;
  onBrowseSessions?: () => void;
};

export function ArchetypeDecisionHelp({ onSettings, onBrowseSessions }: ArchetypeHelpActions) {
  const nextAction = useRef<(() => void) | undefined>(undefined);
  return (
    <Dialog>
      <DialogTrigger asChild>
        <button
          type="button"
          className="text-coslash-accent focus-visible:ring-coslash-accent cursor-pointer rounded pt-1 text-[11px] underline underline-offset-2 focus-visible:ring-2"
        >
          About this signal
        </button>
      </DialogTrigger>
      <DialogContent
        className="coslash-shell max-h-[calc(100svh-2rem)] overflow-y-auto sm:max-w-lg"
        onCloseAutoFocus={(event) => {
          if (!nextAction.current) return;
          event.preventDefault();
          const action = nextAction.current;
          nextAction.current = undefined;
          action();
        }}
      >
        <DialogHeader className="pr-8">
          <DialogTitle>How decisions affect your AMBTI</DialogTitle>
          <DialogDescription>
            The percentage is cited decisions attributed to you divided by all cited decisions in the selected
            window and agent group. Attribution to you requires matching evidence in user-written text.
          </DialogDescription>
        </DialogHeader>
        <p className="text-coslash-muted text-sm">
          At least five cited decisions are needed. A 50% share is neutral; a higher share leans toward Judge,
          and a lower share toward Patron. If unavailable, this signal is left out and your type uses the
          other available signals.
        </p>
        <p className="text-sm font-semibold">To add decision evidence</p>
        <ol className="list-decimal space-y-3 pl-5 text-sm">
          <li>
            In <strong>Settings → Synthesis</strong>, turn on <strong>AI synthesis</strong> and choose an
            installed agent and model. Select <strong>Save settings</strong> if shown; otherwise wait for the
            saved confirmation. If synthesis is already on, skip this step.
          </li>
          <li>
            Return to the session list and open several substantial <strong>local sessions</strong> in your
            chosen window. Opening an eligible session requests synthesis. Let its summary finish, then check
            its decisions and linked evidence. Not every session contains a cited decision.
          </li>
          <li>
            Reopen <strong>AMBTI</strong> after the summaries finish. Five cited decisions across the selected
            sessions unlock this signal; they do not all need to be decisions made by you.
          </li>
        </ol>
        <p className="text-coslash-muted text-xs">
          Synthesis is optional. It sends derived session facts through your chosen agent CLI and its account,
          and paid models can incur charges. Opening this guide does not enable it. Remote records do not
          include these local cited decisions.
        </p>
        {(onSettings || onBrowseSessions) && (
          <DialogFooter>
            {onBrowseSessions && (
              <DialogClose asChild>
                <Button
                  variant="outline"
                  onClick={() => {
                    nextAction.current = onBrowseSessions;
                  }}
                >
                  Browse sessions
                </Button>
              </DialogClose>
            )}
            {onSettings && (
              <DialogClose asChild>
                <Button
                  onClick={() => {
                    nextAction.current = onSettings;
                  }}
                >
                  Open Settings
                </Button>
              </DialogClose>
            )}
          </DialogFooter>
        )}
      </DialogContent>
    </Dialog>
  );
}
