import { CardIcon } from './CardSignals'
import { WorkPill } from './Work'

const sections = { details: 'Overview', work: 'Work', canvas: 'Canvas' }
export type CardSection = keyof typeof sections

export function CardSections({ selected, workEnabled, disabled, cardId, prefix = 'card', onSelect }: {
  prefix?: string; selected: CardSection; workEnabled: boolean; disabled: boolean; cardId: string
  onSelect: (section: CardSection) => void
}) {
  const tabs = (Object.keys(sections) as CardSection[]).filter(key => workEnabled || key !== 'work')
  return <div role="tablist" className="card-sections" aria-label="Card sections">
    {tabs.map((key, index) => (
      <button type="button" key={key} role="tab" id={`${prefix}-tab-${key}`} aria-controls={`${prefix}-panel-${key}`}
        aria-selected={selected === key} tabIndex={selected === key ? 0 : -1} disabled={disabled}
        onClick={() => onSelect(key)}
        onKeyDown={event => {
          let next: number
          switch (event.key) {
            case 'ArrowRight': next = (index + 1) % tabs.length; break
            case 'ArrowLeft': next = (index + tabs.length - 1) % tabs.length; break
            case 'Home': next = 0; break
            case 'End': next = tabs.length - 1; break
            default: return
          }
          event.preventDefault()
          onSelect(tabs[next])
          event.currentTarget.ownerDocument.getElementById(`${prefix}-tab-${tabs[next]}`)?.focus()
        }}>
        <CardIcon name={key} />{sections[key]}{key === 'work' && <WorkPill card={cardId} />}
      </button>
    ))}
  </div>
}
