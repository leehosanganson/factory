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

  Scenario: Help a teammate who lost the password and the phone
    Given "Sam" is on the team
    And "Sam" asks for a code from the phone at every sign-in
    When I reset the two-step sign-in of "Sam"
    And I reset the password of "Sam"
    And "Sam" signs in with the starting password and chooses a new one
    Then "Sam" sees the Board

  Scenario: Let the team grow without me
    Given "Sam" is on the team
    When I name the team "Harbour Lab" and let members invite people
    And "Sam" invites "Kim"
    Then "Kim" is invited to "Harbour Lab"
    When "Kim" opens the link and chooses a password
    Then "Kim" sees the Board
    And I see that "Sam" invited "Kim"

  Scenario: Look at what an agent is doing now
    When I ask for "Count the stars"
    And I open the page of the agent "Claude Code"
    Then the agent is working on "Count the stars"
    When I open the ticket "Count the stars" from there
    Then the ticket is with "Claude Code"

  Scenario: Connect an agent of my own
    When I connect my own agent "Robin"
    And my agent writes the ticket "Water the plants" in "Garden"
    Then "Robin" is connected
    And the ticket "Water the plants" on the Board is from "Robin"
    When I disconnect my agent "Robin"
    Then my agent cannot write tickets any more
