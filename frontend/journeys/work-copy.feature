Feature: Work survives a failed run and a refused push

  @refused @phone
  Scenario: Review a code project answer without changing any files
    Given a Factory that is ready for work
    And I am signed in
    When I ask for "Choose a paint for the shed"
    Then the agent answers "The shed gets sage green."
    And the ticket says no files were changed
    When I close the ticket with Escape
    Then the Board shows "Choose a paint for the shed" under "Ready to review"
    And I find "Choose a paint for the shed" in the Inbox
    When I open "Choose a paint for the shed" from the Inbox
    And I send it back with "Which finish?"
    Then the agent answers "Use a matt finish."
    And the ticket says no files were changed
    When I approve the result
    Then the ticket is done

  @refused
  Scenario: Keep both versions and send the finished one again
    Given a Factory that is ready for work
    And I am signed in
    When I ask for "Draft the menu and stop"
    Then I can download the work from the failed run
    When I open the Board
    And I ask for "Write three ideas"
    Then I can download the work that GitLab refused
    When I press "Try again"
    Then I see that GitLab refused the same work twice
    And I can restore the same files after losing the workspace

  Scenario: Check a correction that did not reach the pull request
    Given the original pull request is open at its previous commit
    And Factory cannot tell whether the correction reached GitHub
    When I press "Check GitHub"
    Then the ticket says "The pull request does not include this change."
    And I can press "Try again"
