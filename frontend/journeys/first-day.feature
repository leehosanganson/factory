Feature: The first day with Factory
  Somebody has just started Factory. They want to see an agent finish real work in a project of their own.

  @phone
  Scenario: From the first sign-in to a finished ticket
    Given a new Factory with a computer that is signed in to Claude Code
    When I sign in
    Then the next step is "Agent"
    When I press "Use Claude Code"
    Then the next step is "Project"
    When I make the project "Weekend"
    And I ask for "Write three ideas for a rainy weekend."
    Then the ticket belongs to "Weekend"
    And the agent answers "I wrote a note with three ideas."
    When I keep the result
    Then the ticket is done
    And "Weekend" has the note "Hello"

  Scenario: The computer has no login
    Given a new Factory with a computer that is not signed in
    When I sign in
    And I press "Use Claude Code"
    Then I read "Sign in on the compute."
    And the next step is "Agent"
    When I press "Use an API key"
    Then I can enter an API key for "Anthropic"

  @phone
  Scenario: Make, rename and remove an agent on a connected computer
    Given a new Factory with a computer that is signed in to Claude Code
    When I sign in
    And I open Users
    And I add the agent "Editor"
    Then the agent "Editor" is ready
    When I rename the agent to "Editor bot"
    Then the agent "Editor bot" is ready
    When I press "Remove agent"
    And I press "Remove"
    Then the agent "Editor bot" is gone

  Scenario: The login of the computer does not work any more
    Given a new Factory with a computer whose login has expired
    When I sign in
    And I press "Use Claude Code"
    Then I read "Sign in again on the compute."
    And the next step is "Agent"
