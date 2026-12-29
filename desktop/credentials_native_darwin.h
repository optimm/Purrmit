#pragma once

enum {
    agentSecurityCredentialCanceled = 0,
    agentSecurityCredentialInvalid = -1,
    agentSecurityCredentialDialogError = -2
};

int agentSecurityPromptCredential(const char *name, unsigned char *buffer, int capacity);
int agentSecurityConfirmAPICredential(const char *name, const char *method, const char *endpoint);
int agentSecurityConfirmCredentialRemoval(const char *name);
