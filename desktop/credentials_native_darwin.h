#pragma once

enum {
    agentSecurityCredentialCanceled = 0,
    agentSecurityCredentialInvalid = -1,
    agentSecurityCredentialDialogError = -2
};

int agentSecurityPromptCredential(const char *name, unsigned char *buffer, int capacity);
int agentSecurityConfirmCredentialRemoval(const char *name);
