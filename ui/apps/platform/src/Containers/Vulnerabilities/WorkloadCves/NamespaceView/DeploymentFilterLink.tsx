import { pluralize } from '@patternfly/react-core';
import { Link } from 'react-router-dom-v5-compat';

import { getQueryString } from 'utils/queryStringUtils';
import { wrapInQuotes } from 'utils/searchUtils';

export type DeploymentFilterLinkProps = {
    deploymentCount: number;
    namespaceName: string;
    clusterName: string;
    vulnMgmtBaseUrl: string;
};

function DeploymentFilterLink({ deploymentCount, namespaceName, clusterName, vulnMgmtBaseUrl }) {
    const query = getQueryString({
        vulnerabilityState: 'OBSERVED',
        entityTab: 'Deployment',
        s: {
            Namespace: wrapInQuotes(namespaceName),
            Cluster: wrapInQuotes(clusterName),
        },
    });
    return (
        <Link to={`${vulnMgmtBaseUrl}${query}`}>{pluralize(deploymentCount, 'deployment')}</Link>
    );
}

export default DeploymentFilterLink;
