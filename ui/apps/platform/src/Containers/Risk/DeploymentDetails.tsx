import { useEffect, useState } from 'react';
import { Alert, Stack } from '@patternfly/react-core';

import { fetchDeployment } from 'services/DeploymentsService';
import type { Deployment } from 'types/deployment.proto';

import ContainerConfigurations from './ContainerConfigurations';
import DeploymentOverview from './DeploymentOverview';

type DeploymentDetailsProps = {
    deployment: Deployment;
};

function DeploymentDetails({ deployment }: DeploymentDetailsProps) {
    // attempt to fetch related deployment to selected alert
    const [relatedDeployment, setRelatedDeployment] = useState<Deployment | null>(deployment);

    useEffect(() => {
        fetchDeployment(deployment.id).then(
            (dep) => setRelatedDeployment(dep),
            () => setRelatedDeployment(null)
        );
    }, [deployment.id, setRelatedDeployment]);

    const resolvedDeployment = relatedDeployment || deployment;

    return (
        <Stack hasGutter>
            {!relatedDeployment && (
                <Alert
                    variant="warning"
                    isInline
                    title="This data is a snapshot of a deployment that no longer exists"
                    component="p"
                />
            )}
            <DeploymentOverview deployment={resolvedDeployment} />
            <ContainerConfigurations deployment={resolvedDeployment} />
        </Stack>
    );
}

export default DeploymentDetails;
