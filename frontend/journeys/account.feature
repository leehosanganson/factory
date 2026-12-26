Feature: Keep my account safe
  A Factory holds a team's work, so signing in is something a person can make stronger.

  Background:
    Given a Factory that is ready for work
    And I am signed in

  Scenario: Change my password
    When I change my password to "an-even-longer-password"
    And I sign out
    Then I cannot sign in with my old password
    When I sign in with the password "an-even-longer-password"
    Then I am in again

  Scenario: Ask for a code from my phone at every sign-in
    When I turn on two-step sign-in
    And I sign out
    And I sign in with my password
    Then Factory asks for a code
    When I enter the code from my phone
    Then I am in again
