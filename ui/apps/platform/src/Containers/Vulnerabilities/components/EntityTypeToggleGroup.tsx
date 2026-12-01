import { ToggleGroup, ToggleGroupItem } from '@patternfly/react-core';

import useURLStringUnion from 'hooks/useURLStringUnion';
import type { NonEmptyArray } from 'utils/type.utils';
import type { EntityTab } from '../types';

type EntityTypeToggleGroupProps<EntityTabType extends EntityTab> = {
    className?: string;
    entityTabs: Readonly<NonEmptyArray<EntityTabType>>;
    onChange: (entityTab: EntityTabType) => void;
};

export function EntityTypeToggleGroup<EntityTabType extends EntityTab>({
    className = '',
    entityTabs,
    onChange,
}: EntityTypeToggleGroupProps<EntityTabType>) {
    const [activeEntityTabKey, setActiveEntityTabKey] = useURLStringUnion('entityTab', entityTabs);

    function handleEntityTabChange(entityTab: EntityTabType) {
        setActiveEntityTabKey(entityTab);
        onChange(entityTab);
    }

    return (
        <ToggleGroup className={className} aria-label="Entity type toggle items">
            {entityTabs.map((tab) => (
                <ToggleGroupItem
                    key={tab}
                    // Entity tabs are singular nouns (CVE, Image, Deployment, Node); show the
                    // plural form without a count. Counts are intentionally omitted to avoid
                    // firing expensive count aggregations just to label these buttons.
                    text={`${tab}s`}
                    buttonId={tab}
                    isSelected={activeEntityTabKey === tab}
                    onChange={() => handleEntityTabChange(tab)}
                />
            ))}
        </ToggleGroup>
    );
}

export default EntityTypeToggleGroup;
