import { Label } from '@patternfly/react-core';
import { EyeIcon } from '@patternfly/react-icons';

export default function WatchedImageLabel() {
    return (
        <Label isCompact variant="outline" color="grey" icon={<EyeIcon />}>
            Watched image
        </Label>
    );
}
