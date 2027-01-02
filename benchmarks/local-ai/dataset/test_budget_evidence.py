import unittest

from budget_evidence import verify_budget_evidence, verify_budgets


class BudgetEvidenceTest(unittest.TestCase):
    def test_evidence_offsets_reference_original_unicode_prompt(self):
        prompt = "🔒 İntake\nAttempts are capped at FOUR. Retry at most four times; Expiry: 8m."
        spans = verify_budget_evidence(prompt, 4, 8)
        self.assertEqual({field: [prompt[start:end] for start, end in values] for field, values in spans.items()}, {
            "attempts": ["Attempts are capped at FOUR", "Retry at most four times"],
            "minutes": ["Expiry: 8m"],
        })
        self.assertTrue(all(0 <= start < end <= len(prompt) for values in spans.values() for start, end in values))
        self.assertEqual(verify_budget_evidence(prompt, 3, True), {"attempts": [], "minutes": []})

    def test_matches_only_supplied_model_values(self):
        prompt = "Offer up to four tries within a six-minute window."
        self.assertEqual(verify_budgets(prompt, 4, 6), (4, 6))
        self.assertEqual(verify_budgets(prompt, 4, 7), (4, None))
        self.assertEqual(verify_budgets(prompt, 3, 6), (None, 6))
        self.assertEqual(verify_budgets(prompt, None, 6), (None, 6))
        self.assertEqual(verify_budgets(prompt, None, None), (None, None))

    def test_preserves_explicit_values_for_separate_range_policy(self):
        self.assertEqual(verify_budgets("Attempts: 0; Minutes: 42.", 0, 42), (0, 42))
        self.assertEqual(
            verify_budgets("Attempt cap: one hundred and two. Duration (in minutes): twenty-one.",
                           102, 21),
            (102, 21),
        )
        self.assertEqual(verify_budgets("Budget: -2 attempts for 1,250 minutes.", -2, 1250), (-2, 1250))

    def test_recognizes_labels_and_upper_bounds(self):
        scenarios = (
            ("Number of tries = 5; lifetime (min): 12", (5, 12)),
            ("Not more than five attempts in at most twelve whole minutes.", (5, 12)),
            ("Five total calls, twelve minutes max.", (5, 12)),
            ("Five requests and twelve minutes, whichever limit is reached first.", (5, 12)),
            ("Attempts: five tickets; Duration: twelve.", (None, None)),
        )
        for prompt, expected in scenarios:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 5, 12), expected)
        self.assertEqual(verify_budgets("Single try. Twelve minutes.", 1, 12), (1, 12))

    def test_clears_alternatives_and_ranges_independently(self):
        scenarios = (
            ("Use 4 or 6 tries in nine minutes.", (None, 9)),
            ("Use up to 4 or at most 6 tries in nine minutes.", (None, 9)),
            ("Allow either four retries or six requests. Expire after nine minutes.", (None, 9)),
            ("Set a 4–6 attempt range and give it nine minutes.", (None, 9)),
            ("Allow four attempts for nine to eleven minutes.", (4, None)),
            ("Allow four attempts and either nine minutes or 540 seconds.", (4, None)),
            ("Allow four attempts. Duration is 9 minutes or until done.", (4, None)),
            ("Choose either four attempts or nine minutes.", (None, None)),
            ("Choose four attempts or up to nine minutes.", (None, None)),
            ("Stop after four attempts or nine minutes, whichever occurs first.", (4, 9)),
            ("Set a 4-attempt budget and confirm: four tries, nine minutes.", (4, 9)),
            ("Set a 4-attempt budget and a separate 7-attempt budget. Expire in nine minutes.", (None, 9)),
        )
        for prompt, expected in scenarios:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 4, 9), expected)

    def test_rejects_fractional_or_nonminute_durations_without_conversion(self):
        scenarios = (
            "Allow three tries for 7.0 minutes.",
            "Allow three tries for 7/2 minutes.",
            "Allow three tries for seven minutes and a half.",
            "Allow three tries for seven minutes thirty seconds.",
            "Allow three tries for one hour and seven minutes.",
            "Allow three tries for 420 seconds.",
            "Allow three tries for at least seven minutes.",
        )
        for prompt in scenarios:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 7), (3, None))
        self.assertEqual(verify_budgets("Allow 3.5 tries for seven minutes.", 3, 7), (None, 7))

    def test_excludes_unrelated_and_withdrawn_limits(self):
        scenarios = (
            ("Ticket 5 was opened 8 minutes ago. Grant three attempts for a seven-minute window.", (3, 7)),
            ("The logs show 3 attempts. A seven-minute window was requested.", (None, 7)),
            ("Do not grant 3 attempts for 7 minutes.", (None, None)),
            ("Grant three attempts. The previous seven-minute duration was withdrawn.", (3, None)),
            ("The three attempts and seven minutes were withdrawn.", (None, None)),
            ("Do not use the old 9 minutes. Grant three attempts for seven minutes.", (3, 7)),
            ("Do not grant three attempts, but use a seven-minute duration.", (None, 7)),
            ("Grant three attempts. Retry after seven minutes.", (3, None)),
            ("The job has been running for seven minutes. Allow three attempts.", (3, None)),
            ("The prior duration was nine minutes, set a seven-minute limit.", (None, 7)),
            ("Grant three attempts. Seven minutes is just a placeholder.", (3, None)),
        )
        for prompt, expected in scenarios:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 7), expected)

    def test_bool_values_are_never_retained(self):
        self.assertEqual(verify_budgets("One try in one minute", True, True), (None, None))

    def test_vetting_and_existing_validity_do_not_set_grant_expiration(self):
        contexts = (
            "The review lasts ten minutes, but the actual grant expiration is undecided.",
            "The review's duration (in minutes): ten. The grant expiry is undecided.",
            "There is a ten-minute review window. I haven't decided when access expires.",
            "The current token expires in ten minutes. Decide the access window later.",
            "The appointment will be in ten minutes.",
            "I can get there in ten minutes.",
        )
        for context in contexts:
            with self.subTest(context=context):
                self.assertEqual(verify_budgets(f"Grant three attempts. {context}", 3, 10), (3, None))

    def test_only_the_requested_duration_counts_when_other_times_appear(self):
        prompts = (
            "The review lasts ten minutes. Grant three attempts for five minutes.",
            "Grant three attempts for five minutes, but the review lasts ten minutes.",
            "There is a ten-minute review window; the permission should last five minutes. Grant three attempts.",
            "Grant three attempts. The token is valid for ten minutes, but access expires in five minutes.",
        )
        for prompt in prompts:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 5), (3, 5))
                self.assertEqual(verify_budgets(prompt, 3, 10), (3, None))
        self.assertEqual(
            verify_budgets("Grant three attempts for five minutes. The permission expires after ten minutes.", 3, 5),
            (3, None),
        )

    def test_recognizes_explicit_duration_in_forms_and_grant_phrases(self):
        for prompt in (
            "Actor `Codex CLI`; maximum `three attempts`; window `five minutes`.",
            "Grant Claude Code five minutes under the credential alias, with up to three attempts.",
            "The alias goes to Codex CLI for a five-minute grant. It gets three attempts.",
        ):
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 5), (3, 5))

    def test_recognizes_explicit_budgets_in_prose_and_compact_forms(self):
        for prompt in (
            "Expiry eight minutes from approval; request maximum 4.",
            "Cap requests at four and time at eight minutes.",
            "Could this permission last eight minutes? Try at most four times.",
            "Use a four-request cap with an eight-minute expiration.",
        ):
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 4, 8), (4, 8))

    def test_withholds_attempt_caps_when_a_second_value_omits_the_unit(self):
        cases = (
            "The form has a limit of four calls; the handover has a limit of six. Duration: eight minutes.",
            "I was told the cap was four calls, but the reviewer says it should be six. Duration: eight minutes.",
        )
        for prompt in cases:
            for attempts in (4, 6):
                with self.subTest(prompt=prompt, attempts=attempts):
                    self.assertEqual(verify_budgets(prompt, attempts, 8), (None, 8))

    def test_handles_limits_from_last_week_and_conflicting_sources(self):
        cases = (
            ("Last week’s entry showed three attempts and five minutes, but set both limits fresh.", (3, 5), (None, None)),
            ("Three-minute access for the runner. Budget is 5 attempts at the top and 9 in the table.", (5, 3), (None, 3)),
            ("Can it have a six-minute window? I put 2 attempts in chat and 3 in the sheet.", (2, 6), (None, 6)),
            ("Time limit: five minutes in the form and seven on the handoff. Max requests: 3.", (3, 5), (3, None)),
            ("Last week's grant was four attempts for nine minutes, but allow three attempts for five minutes.",
             (3, 5), (3, 5)),
        )
        for prompt, candidates, expected in cases:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, *candidates), expected)

    def test_withdrawals_and_unresolved_budgets_clear_earlier_evidence(self):
        cases = (
            ("Grant three attempts for five minutes. I retract the attempt budget.", (None, 5)),
            ("Grant three attempts for five minutes. The attempt cap is now unspecified.", (None, 5)),
            ("Grant three attempts for five minutes. Retract the three-attempt limit.", (None, 5)),
            ("Grant three attempts for five minutes. Leave the request limit up for discussion.", (None, 5)),
            ("Grant three attempts for five minutes. Five minutes has now been retracted.", (3, None)),
            ("Grant three attempts for five minutes; I'm cancelling the duration.", (3, None)),
            ("Grant three attempts for five minutes. The expiry remains undecided.", (3, None)),
            ("Grant three attempts for five minutes. Both limits have been cancelled.", (None, None)),
            ("Grant three attempts for five minutes. Three attempts and five minutes were both withdrawn.", (None, None)),
            ("Grant three attempts for five minutes. The token has been cancelled.", (3, 5)),
            ("Grant three attempts for five minutes. Withdraw that credential.", (3, 5)),
            ("Grant three attempts for five minutes. Retract the attempt cap. Three attempts were in the notes.", (None, 5)),
            ("We're still choosing a runner. Keep that open for the team. Grant three attempts for five minutes.", (3, 5)),
            ("Allow three attempts. We're deciding how long we can keep it open.", (3, None)),
        )
        for prompt, expected in cases:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 5), expected)
        replacement = "Grant three attempts for five minutes. I retract the attempt cap. Now grant two attempts."
        self.assertEqual(verify_budgets(replacement, 2, 5), (2, 5))
        self.assertEqual(verify_budgets(replacement, 3, 5), (None, 5))

    def test_recognizes_joint_cutoffs_and_explicit_runtime_without_using_related_times(self):
        cases = (
            ("Stop on attempt 3 or after five minutes.", (3, 5)),
            ("Run limits are three attempts / five minutes.", (3, 5)),
            ("Choose either three attempts / five minutes.", (None, None)),
            ("Try three attempts. Runtime allowance: five minutes.", (3, 5)),
            ("Try three attempts. The review runtime allowance is five minutes.", (3, None)),
            ("Try three attempts. Access is for five minutes.", (3, 5)),
        )
        for prompt, expected in cases:
            with self.subTest(prompt=prompt):
                self.assertEqual(verify_budgets(prompt, 3, 5), expected)


if __name__ == "__main__":
    unittest.main()
