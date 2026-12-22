import { Link } from 'react-router-dom-v5-compat';
import {
    getIntegrationsListPath,
    signatureIntegrationDescriptor as descriptor,
    signatureIntegrationsSource as source,
} from 'Containers/Integrations/utils/integrationsList';

import usePermissions from 'hooks/usePermissions';

import type { SignatureVerificationResult } from '../../types';

export type SignatureIntegrationLinkProps = {
    result: SignatureVerificationResult;
};

function SignatureIntegrationLink({ result }: SignatureIntegrationLinkProps) {
    const { hasReadAccess } = usePermissions();
    const displayName = result.verifierName || result.verifierId;
    const { type } = descriptor;
    // ROX-40093: verifierId is server-provided, so encode it to keep it a single path segment.
    const detailsUrl = `${getIntegrationsListPath(source, type)}/view/${encodeURIComponent(
        result.verifierId
    )}`;

    if (hasReadAccess('Integration')) {
        return <Link to={detailsUrl}>{displayName}</Link>;
    }

    return <>{displayName}</>;
}

export default SignatureIntegrationLink;
