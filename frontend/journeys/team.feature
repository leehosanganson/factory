Feature: People and agents in one team
  Joining takes one link. A new teammate sees the shared work at once, and an agent is a teammate with a name.

  Background:
    Given a Factory that is ready for work
    And I am signed in
    And the project "Garden"

  Scenario: Open an invite link and find the shared project
    When I invite "sam"
    And "sam" opens the link and chooses a password
    Then "sam" sees the Board
    And "sam" can open the project "Garden"

  Scenario: Remove a teammate who leaves
    Given "Sam" is on the team
    When I remove "Sam" from the team
    Then "Sam" cannot sign in any more

  Scenario: Give an agent a name and work with it
    When I name the agent "Robin"
    And I ask for "Write three ideas"
    Then the ticket is with "Robin"
    And the agent answers "I wrote a note with three ideas."
