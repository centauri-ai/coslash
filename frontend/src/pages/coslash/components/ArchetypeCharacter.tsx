import { Bot } from 'lucide-react';
import { cn } from '@/lib/utils';

export function ArchetypeCharacter({ code, className }: { code: string; className: string }) {
  const classes = cn('shrink-0', className);
  if (!/^[EI][SN][TF][JP]$/.test(code))
    return <Bot aria-hidden="true" className={cn('text-coslash-muted', classes)} />;
  return <img src={`/archetypes/${code}.svg`} alt="" className={classes} draggable={false} />;
}
