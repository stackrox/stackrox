# Microsoft Teams notifications

In Microsoft Teams, create a workflow for the destination channel or chat using the **When a Teams webhook request is received** trigger. Use a webhook that accepts requests without a Microsoft Entra ID token. In StackRox, open the **Microsoft Teams** integration and enter the workflow's webhook URL as the **Default Teams webhook**. A deployment annotation can supply a different workflow webhook for its policy alerts.

The notifier sends a `message` with a single Adaptive Card attachment. Teams workflow templates that post webhook alerts can use the attachment directly. In a custom workflow, pass the attachment's `content` object to the action that posts the Adaptive Card. Update any custom action that reads the previous notification fields to use the card body.

Select **Test** in StackRox, then verify that the card appears in the destination. StackRox reports whether the webhook accepted the request. If the card does not appear, check the workflow's run history for errors in the posting action.

See [Microsoft's guide to incoming webhooks in Teams](https://learn.microsoft.com/en-us/microsoftteams/platform/webhooks-and-connectors/how-to/add-incoming-webhook) for workflow setup.
